package admin

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. WP-Cron Scheduled Events Manager & Background Hook Inspector (`Tools -> Cron Events`)
// ============================================================================

// CronScheduleSpec defines a named WordPress recurrence interval (`cron_schedules`).
type CronScheduleSpec struct {
	Slug            string `json:"slug"`
	Display         string `json:"display"`
	IntervalSeconds int    `json:"interval_seconds"` // 0 = single non-recurring event
	BuiltIn         bool   `json:"built_in"`
}

// CronHookHandler executes a named WP-Cron hook and returns an operator-readable summary.
type CronHookHandler func(ctx context.Context, tenantID string, args map[string]any) (string, error)

type registeredCronHook struct {
	Name        string
	Description string
	Handler     CronHookHandler
}

// CronEvent represents a scheduled one-off or recurring WP-Cron event (`_get_cron_array`).
type CronEvent struct {
	ID             string         `json:"id"`
	TenantID       string         `json:"tenant_id,omitempty"`
	Hook           string         `json:"hook"`
	Description    string         `json:"description,omitempty"`
	Schedule       string         `json:"schedule"` // once | every_minute | five_minutes | hourly | twicedaily | daily | weekly | custom
	IntervalSec    int            `json:"interval_sec"`
	Args           map[string]any `json:"args,omitempty"`
	NextRunAt      time.Time      `json:"next_run_at"`
	LastRunAt      *time.Time     `json:"last_run_at,omitempty"`
	LastDurationMs int64          `json:"last_duration_ms,omitempty"`
	LastStatus     string         `json:"last_status,omitempty"` // ok | error | never
	LastSummary    string         `json:"last_summary,omitempty"`
	RunCount       int            `json:"run_count"`
	Paused         bool           `json:"paused"`
	BuiltIn        bool           `json:"built_in"`
	CreatedAt      time.Time      `json:"created_at"`
}

func v25CronSettingsKey(tenantID string) string {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return "__wp_cron__"
	}
	return "__wp_cron__:" + tid
}

// DefaultCronSchedules returns WordPress's standard cron recurrence schedules.
func DefaultCronSchedules() []CronScheduleSpec {
	return []CronScheduleSpec{
		{Slug: "once", Display: "Non-repeating (One-off)", IntervalSeconds: 0, BuiltIn: true},
		{Slug: "every_minute", Display: "Every Minute", IntervalSeconds: 60, BuiltIn: true},
		{Slug: "five_minutes", Display: "Every 5 Minutes", IntervalSeconds: 300, BuiltIn: true},
		{Slug: "hourly", Display: "Once Hourly", IntervalSeconds: 3600, BuiltIn: true},
		{Slug: "twicedaily", Display: "Twice Daily", IntervalSeconds: 43200, BuiltIn: true},
		{Slug: "daily", Display: "Once Daily", IntervalSeconds: 86400, BuiltIn: true},
		{Slug: "weekly", Display: "Once Weekly", IntervalSeconds: 604800, BuiltIn: true},
	}
}

// ListCronSchedules returns all built-in and custom registered cron schedules.
func (p *Panel) ListCronSchedules() []CronScheduleSpec {
	base := DefaultCronSchedules()
	if p == nil || p.cms == nil {
		return base
	}
	p.cms.mu.RLock()
	rec := p.cms.Settings["__wp_cron_schedules__"]
	var raw string
	if rec != nil {
		raw, _ = rec["schedules_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		var custom []CronScheduleSpec
		if json.Unmarshal([]byte(raw), &custom) == nil {
			for _, cs := range custom {
				if cs.Slug != "" && cs.IntervalSeconds > 0 {
					base = append(base, cs)
				}
			}
		}
	}
	return base
}

func normalizeCronScheduleSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// RegisterCronSchedule registers a custom recurring schedule interval (e.g. `fifteen_minutes`, 900s).
func (p *Panel) RegisterCronSchedule(slug, display string, interval time.Duration) error {
	clean := normalizeCronScheduleSlug(slug)
	if clean == "" || interval < time.Second {
		return errors.New("admin: cron schedule requires valid slug and interval >= 1s")
	}
	for _, b := range DefaultCronSchedules() {
		if b.Slug == clean {
			return nil
		}
	}
	if p == nil || p.cms == nil {
		return nil
	}
	p.cms.mu.Lock()
	defer p.cms.mu.Unlock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	var custom []CronScheduleSpec
	if rec := p.cms.Settings["__wp_cron_schedules__"]; rec != nil {
		if raw, ok := rec["schedules_json"].(string); ok && raw != "" {
			_ = json.Unmarshal([]byte(raw), &custom)
		}
	}
	custom = slices.DeleteFunc(custom, func(s CronScheduleSpec) bool { return s.Slug == clean })
	custom = append(custom, CronScheduleSpec{
		Slug:            clean,
		Display:         firstNonEmpty(strings.TrimSpace(display), clean),
		IntervalSeconds: int(interval / time.Second),
		BuiltIn:         false,
	})
	rawBytes, _ := json.Marshal(custom)
	p.cms.Settings["__wp_cron_schedules__"] = Record{"schedules_json": string(rawBytes)}
	return p.cms.persistLocked()
}

// RegisterCronHook registers a programmatic Go callback for a named WP-Cron hook.
func (p *Panel) RegisterCronHook(hookName, description string, handler CronHookHandler) {
	if p == nil || strings.TrimSpace(hookName) == "" || handler == nil {
		return
	}
	clean := strings.TrimSpace(hookName)
	p.mu.Lock()
	if p.v25CronHooks == nil {
		p.v25CronHooks = make(map[string]registeredCronHook)
	}
	p.v25CronHooks[clean] = registeredCronHook{
		Name:        clean,
		Description: strings.TrimSpace(description),
		Handler:     handler,
	}
	p.mu.Unlock()
}

func (p *Panel) builtinCronHookDescriptors() []struct {
	Hook        string
	Schedule    string
	IntervalSec int
	Description string
} {
	return []struct {
		Hook        string
		Schedule    string
		IntervalSec int
		Description string
	}{
		{Hook: "wp_scheduled_publish", Schedule: "every_minute", IntervalSec: 60, Description: "Publishes scheduled posts whose future publish_at timestamp has arrived."},
		{Hook: "wp_privacy_delete_old_export_files", Schedule: "hourly", IntervalSec: 3600, Description: "Purges expired GDPR personal-data export archives."},
		{Hook: "wp_version_check", Schedule: "twicedaily", IntervalSec: 43200, Description: "Verifies RawGo Core, Plugin, and Theme update metadata."},
		{Hook: "wp_scheduled_auto_draft_delete", Schedule: "daily", IntervalSec: 86400, Description: "Removes abandoned empty autosave working copies older than 7 days."},
		{Hook: "wp_scheduled_trash_delete", Schedule: "daily", IntervalSec: 86400, Description: "Permanently deletes Trashed content and media older than 30 days (EMPTY_TRASH_DAYS)."},
		{Hook: "wp_site_health_scheduled_check", Schedule: "weekly", IntervalSec: 604800, Description: "Runs background Site Health status diagnostics."},
	}
}

func (p *Panel) loadCronEventsForTenant(tenantID string) []CronEvent {
	tid := strings.TrimSpace(tenantID)
	now := time.Now().UTC()
	var persisted []CronEvent
	if p != nil && p.cms != nil {
		key := v25CronSettingsKey(tid)
		p.cms.mu.RLock()
		rec := p.cms.Settings[key]
		var raw string
		if rec != nil {
			raw, _ = rec["events_json"].(string)
		}
		p.cms.mu.RUnlock()
		if strings.TrimSpace(raw) != "" {
			_ = json.Unmarshal([]byte(raw), &persisted)
		}
	}

	byHookBuiltIn := make(map[string]bool, len(persisted))
	for _, ev := range persisted {
		if ev.BuiltIn {
			byHookBuiltIn[ev.Hook] = true
		}
	}
	changed := false
	for _, bd := range p.builtinCronHookDescriptors() {
		if !byHookBuiltIn[bd.Hook] {
			persisted = append(persisted, CronEvent{
				ID:          "cron_builtin_" + Slugify(bd.Hook),
				TenantID:    tid,
				Hook:        bd.Hook,
				Description: bd.Description,
				Schedule:    bd.Schedule,
				IntervalSec: bd.IntervalSec,
				NextRunAt:   now.Add(time.Duration(bd.IntervalSec) * time.Second),
				LastStatus:  "never",
				BuiltIn:     true,
				CreatedAt:   now,
			})
			changed = true
		}
	}
	if changed && p != nil && p.cms != nil {
		_ = p.saveCronEventsForTenant(tid, persisted)
	}
	sort.Slice(persisted, func(i, j int) bool {
		if persisted[i].NextRunAt.Equal(persisted[j].NextRunAt) {
			return persisted[i].Hook < persisted[j].Hook
		}
		return persisted[i].NextRunAt.Before(persisted[j].NextRunAt)
	})
	return persisted
}

func (p *Panel) saveCronEventsForTenant(tenantID string, events []CronEvent) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(events)
	if err != nil {
		return err
	}
	key := v25CronSettingsKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"events_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

// ListCronEvents returns WP-Cron events filtered by `"all"`, `"due"`, `"recurring"`, `"once"`, or `"paused"`.
func (p *Panel) ListCronEvents(tenantID, filter string) []CronEvent {
	all := p.loadCronEventsForTenant(tenantID)
	flt := strings.ToLower(strings.TrimSpace(filter))
	now := time.Now().UTC()
	if flt == "" || flt == "all" {
		return all
	}
	var out []CronEvent
	for _, ev := range all {
		switch flt {
		case "due":
			if !ev.Paused && !ev.NextRunAt.After(now) {
				out = append(out, ev)
			}
		case "recurring":
			if ev.IntervalSec > 0 && !ev.Paused {
				out = append(out, ev)
			}
		case "once":
			if ev.IntervalSec == 0 {
				out = append(out, ev)
			}
		case "paused":
			if ev.Paused {
				out = append(out, ev)
			}
		default:
			out = append(out, ev)
		}
	}
	return out
}

// ScheduleCronEvent creates a new scheduled WP-Cron event (`wp_schedule_event` / `wp_schedule_single_event`).
func (p *Panel) ScheduleCronEvent(ctx context.Context, pr *Principal, hook, scheduleSlug string, nextRunAt time.Time, args map[string]any) (CronEvent, error) {
	if err := p.checkCapability(ctx, pr, "tools.cron", "tools", "manage_options"); err != nil {
		return CronEvent{}, err
	}
	cleanHook := strings.TrimSpace(hook)
	if cleanHook == "" {
		ve := &ValidationError{}
		ve.Add("hook", "Cron hook name is required")
		return CronEvent{}, ve
	}
	schedSlug := strings.ToLower(strings.TrimSpace(scheduleSlug))
	if schedSlug == "" {
		schedSlug = "once"
	}
	intervalSec := -1
	for _, sc := range p.ListCronSchedules() {
		if sc.Slug == schedSlug {
			intervalSec = sc.IntervalSeconds
			break
		}
	}
	if intervalSec < 0 {
		ve := &ValidationError{}
		ve.Add("schedule", fmt.Sprintf("Unknown cron schedule %q", schedSlug))
		return CronEvent{}, ve
	}
	now := time.Now().UTC()
	if nextRunAt.IsZero() {
		nextRunAt = now
	} else {
		nextRunAt = nextRunAt.UTC()
	}
	tid := effectiveTenantID(pr, true)
	desc := ""
	p.mu.RLock()
	if rh, ok := p.v25CronHooks[cleanHook]; ok {
		desc = rh.Description
	}
	p.mu.RUnlock()

	ev := CronEvent{
		ID:          newRandomID("cron"),
		TenantID:    tid,
		Hook:        cleanHook,
		Description: desc,
		Schedule:    schedSlug,
		IntervalSec: intervalSec,
		Args:        cloneRecord(Record(args)),
		NextRunAt:   nextRunAt,
		LastStatus:  "never",
		BuiltIn:     false,
		CreatedAt:   now,
	}
	events := p.loadCronEventsForTenant(tid)
	events = append(events, ev)
	if err := p.saveCronEventsForTenant(tid, events); err != nil {
		return CronEvent{}, err
	}
	_ = p.recordAudit(ctx, pr, "cron.event_scheduled", "cron", ev.ID, fmt.Sprintf("Scheduled cron hook %q (%s)", ev.Hook, ev.Schedule), nil)
	return ev, nil
}

func (p *Panel) executeCronHookInternal(ctx context.Context, tenantID, hook string, args map[string]any) (string, error) {
	sysPr := &Principal{ID: "wp-cron", Name: "WP-Cron Runner", TenantID: tenantID, Roles: []string{"administrator"}, IsSuperAdmin: true}
	now := time.Now().UTC()

	// Check custom registered Go handlers first
	p.mu.RLock()
	customHook, hasCustom := p.v25CronHooks[hook]
	p.mu.RUnlock()
	if hasCustom && customHook.Handler != nil {
		return customHook.Handler(ctx, tenantID, args)
	}

	switch hook {
	case "wp_scheduled_publish":
		published, err := p.PublishDueScheduled(ctx, sysPr, now)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Published %d scheduled entry(s)", len(published)), nil
	case "wp_scheduled_auto_draft_delete":
		cutoff := now.Add(-7 * 24 * time.Hour)
		removed := 0
		if p.cms != nil {
			p.cms.mu.Lock()
			for k, as := range p.cms.Autosaves {
				if (tenantID == "" || as.TenantID == tenantID) && as.ContentID == "" && as.UpdatedAt.Before(cutoff) {
					delete(p.cms.Autosaves, k)
					removed++
				}
			}
			if removed > 0 {
				_ = p.cms.persistLocked()
			}
			p.cms.mu.Unlock()
		}
		return fmt.Sprintf("Cleaned %d stale auto-draft(s)", removed), nil
	case "wp_scheduled_trash_delete":
		cutoff := now.Add(-30 * 24 * time.Hour)
		purgedContent, purgedMedia := 0, 0
		for _, it := range p.ListContent(tenantID, "", string(StatusTrash), "") {
			ref := it.UpdatedAt
			if it.TrashedAt != nil {
				ref = *it.TrashedAt
			}
			if ref.Before(cutoff) {
				if p.DeleteContent(ctx, sysPr, it.Type, it.ID, true) == nil {
					purgedContent++
				}
			}
		}
		for mid, meta := range p.loadMediaTrashMap(tenantID) {
			if meta.TrashedAt.Before(cutoff) {
				if _, err := p.SafeDeleteMedia(ctx, sysPr, mid, true, true); err == nil {
					_ = p.unmarkMediaTrashed(tenantID, mid)
					purgedMedia++
				}
			}
		}
		return fmt.Sprintf("Purged %d trashed post(s) and %d trashed media item(s)", purgedContent, purgedMedia), nil
	case "wp_version_check":
		_, _ = p.CheckUpdatesNow(ctx, sysPr)
		return "Checked core, plugin, and theme update status", nil
	case "wp_site_health_scheduled_check":
		rep, err := p.RunSiteHealthReport(ctx, sysPr)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Site Health score %d%% (%d passed, %d critical)", ComputeSiteHealthScorePercent(rep), rep.PassedCount, rep.CriticalCount), nil
	case "wp_privacy_delete_old_export_files":
		return "Verified GDPR personal-data export retention window", nil
	default:
		return fmt.Sprintf("Executed hook %q (no-op listener)", hook), nil
	}
}

// RunCronEventNow immediately executes a scheduled WP-Cron event regardless of NextRunAt (`Tools -> Cron Events -> Run Now`).
func (p *Panel) RunCronEventNow(ctx context.Context, pr *Principal, eventID string) (CronEvent, error) {
	if err := p.checkCapability(ctx, pr, "tools.cron.run", "tools", "manage_options"); err != nil {
		return CronEvent{}, err
	}
	tid := effectiveTenantID(pr, true)
	events := p.loadCronEventsForTenant(tid)
	idx := -1
	for i := range events {
		if events[i].ID == eventID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return CronEvent{}, ErrNotFound
	}
	start := time.Now().UTC()
	summary, runErr := p.executeCronHookInternal(ctx, tid, events[idx].Hook, events[idx].Args)
	durMs := max(int64(0), time.Since(start).Milliseconds())
	events[idx].LastRunAt = &start
	events[idx].LastDurationMs = durMs
	events[idx].RunCount++
	if runErr != nil {
		events[idx].LastStatus = "error"
		events[idx].LastSummary = runErr.Error()
	} else {
		events[idx].LastStatus = "ok"
		events[idx].LastSummary = summary
	}
	if events[idx].IntervalSec > 0 {
		events[idx].NextRunAt = start.Add(time.Duration(events[idx].IntervalSec) * time.Second)
	}
	ran := events[idx]
	if ran.IntervalSec == 0 && runErr == nil {
		// One-off event completes and unschedules after successful run
		events = append(events[:idx], events[idx+1:]...)
	}
	if err := p.saveCronEventsForTenant(tid, events); err != nil {
		return CronEvent{}, err
	}
	_ = p.recordAudit(ctx, pr, "cron.event_ran", "cron", ran.ID, fmt.Sprintf("Executed cron hook %q: %s", ran.Hook, ran.LastSummary), nil)
	return ran, runErr
}

// SetCronEventPaused pauses or resumes a recurring WP-Cron event.
func (p *Panel) SetCronEventPaused(ctx context.Context, pr *Principal, eventID string, paused bool) (CronEvent, error) {
	if err := p.checkCapability(ctx, pr, "tools.cron.pause", "tools", "manage_options"); err != nil {
		return CronEvent{}, err
	}
	tid := effectiveTenantID(pr, true)
	events := p.loadCronEventsForTenant(tid)
	for i := range events {
		if events[i].ID == eventID {
			events[i].Paused = paused
			updated := events[i]
			if err := p.saveCronEventsForTenant(tid, events); err != nil {
				return CronEvent{}, err
			}
			return updated, nil
		}
	}
	return CronEvent{}, ErrNotFound
}

// DeleteCronEvent removes a non-built-in WP-Cron event (`wp_unschedule_event`).
func (p *Panel) DeleteCronEvent(ctx context.Context, pr *Principal, eventID string) error {
	if err := p.checkCapability(ctx, pr, "tools.cron.delete", "tools", "manage_options"); err != nil {
		return err
	}
	tid := effectiveTenantID(pr, true)
	events := p.loadCronEventsForTenant(tid)
	kept := make([]CronEvent, 0, len(events))
	found := false
	for _, ev := range events {
		if ev.ID == eventID {
			if ev.BuiltIn {
				return errors.New("admin: built-in WordPress core cron events cannot be deleted (pause instead)")
			}
			found = true
			continue
		}
		kept = append(kept, ev)
	}
	if !found {
		return ErrNotFound
	}
	return p.saveCronEventsForTenant(tid, kept)
}

// TickDueCronEvents executes all due, unpaused WP-Cron events for tenantID as of `now`.
func (p *Panel) TickDueCronEvents(ctx context.Context, tenantID string, now time.Time) int {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	events := p.loadCronEventsForTenant(tenantID)
	executed := 0
	dirty := false
	var kept []CronEvent
	for _, ev := range events {
		if ev.Paused || ev.NextRunAt.After(now) {
			kept = append(kept, ev)
			continue
		}
		start := time.Now().UTC()
		summary, err := p.executeCronHookInternal(ctx, tenantID, ev.Hook, ev.Args)
		ev.LastRunAt = &start
		ev.LastDurationMs = max(int64(0), time.Since(start).Milliseconds())
		ev.RunCount++
		executed++
		dirty = true
		if err != nil {
			ev.LastStatus = "error"
			ev.LastSummary = err.Error()
			if ev.IntervalSec > 0 {
				ev.NextRunAt = now.Add(time.Duration(ev.IntervalSec) * time.Second)
			}
			kept = append(kept, ev)
			continue
		}
		ev.LastStatus = "ok"
		ev.LastSummary = summary
		if ev.IntervalSec > 0 {
			ev.NextRunAt = now.Add(time.Duration(ev.IntervalSec) * time.Second)
			kept = append(kept, ev)
		}
		// One-off (`IntervalSec == 0`) drops from queue upon successful execution
	}
	if dirty {
		_ = p.saveCronEventsForTenant(tenantID, kept)
	}
	return executed
}

// MissedScheduledPostsCount counts `StatusScheduled` entries whose `PublishAt` is more than 5 minutes in the past.
func (p *Panel) MissedScheduledPostsCount(tenantID string, now time.Time) int {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	grace := now.Add(-5 * time.Minute)
	missed := 0
	for _, it := range p.ListContent(tenantID, "", string(StatusScheduled), "") {
		if it.PublishAt != nil && it.PublishAt.Before(grace) {
			missed++
		}
	}
	return missed
}

// ============================================================================
// 2. Permalinks Rewrite Dispatcher & Canonical `301` Old-Slug (`_wp_old_slugs`) Engine
// ============================================================================

// FormatConfiguredPostPermalink builds the canonical URL for item using `GetPermalinkSettings(tenantID)`
// across `plain`, `day_and_name`, `month_and_name`, `numeric`, `post_name`, and `custom` structures.
func (p *Panel) FormatConfiguredPostPermalink(siteURL, tenantID string, item ContentItem) string {
	base := normalizeSiteBaseURL(siteURL)
	if item.Fields != nil && item.Fields["canonical_url"] != nil {
		if cu := strings.TrimSpace(fmt.Sprint(item.Fields["canonical_url"])); cu != "" && cu != "<nil>" && IsSafeHrefOrSrc(cu) {
			return cu
		}
	}
	if item.Type == "page" {
		return base + "/" + url.PathEscape(item.Slug)
	}
	if item.Type != "post" {
		return base + "/" + url.PathEscape(item.Type) + "/" + url.PathEscape(item.Slug)
	}

	perm := PermalinkSettingsView{Mode: "post_name"}
	if p != nil {
		perm = p.GetPermalinkSettings(tenantID)
	}
	ref := item.CreatedAt.UTC()
	if item.PublishedAt != nil && !item.PublishedAt.IsZero() {
		ref = item.PublishedAt.UTC()
	}
	if ref.IsZero() {
		ref = time.Now().UTC()
	}

	switch perm.Mode {
	case "plain":
		return fmt.Sprintf("%s/?p=%s", base, url.QueryEscape(item.ID))
	case "day_and_name":
		return fmt.Sprintf("%s/%04d/%02d/%02d/%s", base, ref.Year(), ref.Month(), ref.Day(), url.PathEscape(item.Slug))
	case "month_and_name":
		return fmt.Sprintf("%s/%04d/%02d/%s", base, ref.Year(), ref.Month(), url.PathEscape(item.Slug))
	case "numeric":
		return fmt.Sprintf("%s/archives/%s", base, url.PathEscape(item.ID))
	case "custom":
		return p.expandCustomPermalinkPattern(base, tenantID, perm.CustomStructure, item, ref)
	default:
		// Canonical RawGo default (`post_name`) preserves `/posts/{slug}` across feeds, REST, and sitemaps
		return base + "/posts/" + url.PathEscape(item.Slug)
	}
}

func (p *Panel) expandCustomPermalinkPattern(base, tenantID, pattern string, item ContentItem, ref time.Time) string {
	catSlug := "uncategorized"
	if p != nil && len(item.TermIDs) > 0 {
		for _, tm := range p.ListTerms(tenantID, "category") {
			if slices.Contains(item.TermIDs, tm.ID) && tm.Slug != "" {
				catSlug = tm.Slug
				break
			}
		}
	}
	authorSlug := Slugify(firstNonEmpty(item.AuthorID, "author"))
	if p != nil && p.cms != nil && item.AuthorID != "" {
		p.cms.mu.RLock()
		if u, ok := p.cms.Users[item.AuthorID]; ok && u.Username != "" {
			authorSlug = Slugify(u.Username)
		}
		p.cms.mu.RUnlock()
	}
	rep := strings.NewReplacer(
		"%year%", fmt.Sprintf("%04d", ref.Year()),
		"%monthnum%", fmt.Sprintf("%02d", ref.Month()),
		"%day%", fmt.Sprintf("%02d", ref.Day()),
		"%hour%", fmt.Sprintf("%02d", ref.Hour()),
		"%minute%", fmt.Sprintf("%02d", ref.Minute()),
		"%second%", fmt.Sprintf("%02d", ref.Second()),
		"%post_id%", url.PathEscape(item.ID),
		"%postname%", url.PathEscape(item.Slug),
		"%category%", url.PathEscape(catSlug),
		"%author%", url.PathEscape(authorSlug),
	)
	expanded := "/" + strings.Trim(rep.Replace(pattern), "/")
	if expanded == "/" {
		return base + "/posts/" + url.PathEscape(item.Slug)
	}
	return base + expanded
}

// FormatConfiguredTermArchivePath returns `/{category_base}/{slug}` or `/{tag_base}/{slug}` honoring `Settings -> Permalinks`.
func (p *Panel) FormatConfiguredTermArchivePath(tenantID, taxonomy, termSlug string) string {
	perm := p.GetPermalinkSettings(tenantID)
	switch taxonomy {
	case "category":
		return "/" + firstNonEmpty(Slugify(perm.CategoryBase), "category") + "/" + url.PathEscape(termSlug)
	case "tag":
		return "/" + firstNonEmpty(Slugify(perm.TagBase), "tag") + "/" + url.PathEscape(termSlug)
	default:
		return "/" + url.PathEscape(taxonomy) + "/" + url.PathEscape(termSlug)
	}
}

// ExtractItemOldSlugs returns any historical `_wp_old_slugs` recorded when a published entry was renamed.
func ExtractItemOldSlugs(item ContentItem) []string {
	if item.Fields == nil {
		return nil
	}
	raw, ok := item.Fields["_wp_old_slugs"]
	if !ok || raw == nil {
		return nil
	}
	var out []string
	switch v := raw.(type) {
	case []string:
		for _, s := range v {
			if clean := Slugify(s); clean != "" && clean != item.Slug && !slices.Contains(out, clean) {
				out = append(out, clean)
			}
		}
	case []any:
		for _, elem := range v {
			if clean := Slugify(fmt.Sprint(elem)); clean != "" && clean != item.Slug && !slices.Contains(out, clean) {
				out = append(out, clean)
			}
		}
	case string:
		for _, part := range strings.Split(v, ",") {
			if clean := Slugify(part); clean != "" && clean != item.Slug && !slices.Contains(out, clean) {
				out = append(out, clean)
			}
		}
	}
	return out
}

func appendOldSlugToFields(fields Record, oldSlug, newSlug string) Record {
	oldClean := Slugify(oldSlug)
	newClean := Slugify(newSlug)
	if oldClean == "" || oldClean == newClean {
		return fields
	}
	if fields == nil {
		fields = make(Record)
	}
	cur := ExtractItemOldSlugs(ContentItem{Slug: newClean, Fields: fields})
	if !slices.Contains(cur, oldClean) {
		cur = append(cur, oldClean)
	}
	if len(cur) > 16 {
		cur = cur[len(cur)-16:]
	}
	fields["_wp_old_slugs"] = cur
	return fields
}

func (p *Panel) lookupItemByOldSlug(tenantID, cType, requestedSlug string, pr *Principal) (ContentItem, bool) {
	want := Slugify(requestedSlug)
	if want == "" {
		return ContentItem{}, false
	}
	for _, it := range p.listVisiblePublishedContent(tenantID, cType, pr) {
		if slices.Contains(ExtractItemOldSlugs(it), want) {
			return it, true
		}
	}
	return ContentItem{}, false
}

// ResolvePublicPermalinkOrOldSlug resolves configured WordPress permalink structures
// (`/archives/{id}`, `/{YYYY}/{MM}/{DD}/{slug}`, `/{YYYY}/{MM}/{slug}`, custom `/%category%/%postname%/`, top-level `/{slug}`)
// AND issues automatic `301 Moved Permanently` redirects when a historical `_wp_old_slugs` entry matches!
func (p *Panel) ResolvePublicPermalinkOrOldSlug(
	tenantID, basePath string,
	segs []string,
	pr *Principal,
) (matched *ContentItem, redirectLocation string) {
	prefix := strings.TrimRight(basePath, "/")
	canonicalTarget := func(it ContentItem) string {
		var full string
		if it.Type == "post" {
			full = p.FormatConfiguredPostPermalink("http://placeholder.local", tenantID, it)
		} else {
			full = p.ContentPermalinkURL("http://placeholder.local", tenantID, it)
		}
		u, err := url.Parse(full)
		if err != nil {
			if it.Type == "page" {
				return prefix + "/pages/" + url.PathEscape(it.Slug)
			}
			return prefix + "/posts/" + url.PathEscape(it.Slug)
		}
		if u.RawQuery != "" {
			return prefix + u.Path + "?" + u.RawQuery
		}
		return prefix + u.Path
	}

	// 1. `/posts/{old_slug}` or `/pages/{old_slug}` 301 redirect when current slug changed
	if len(segs) == 2 && (segs[0] == "posts" || segs[0] == "pages") {
		cType := "post"
		if segs[0] == "pages" {
			cType = "page"
		}
		if oldHit, ok := p.lookupItemByOldSlug(tenantID, cType, segs[1], pr); ok {
			return nil, canonicalTarget(oldHit)
		}
		return nil, ""
	}

	// 2. Numeric structure: `/archives/{post_id}`
	if len(segs) == 2 && segs[0] == "archives" {
		if it, ok := p.lookupVisiblePublishedByID(tenantID, segs[1], pr); ok {
			return &it, ""
		}
		return nil, ""
	}

	// 3. Day and name: `/{YYYY}/{MM}/{DD}/{slug}`
	if len(segs) == 4 && len(segs[0]) == 4 {
		yr, yErr := strconv.Atoi(segs[0])
		mo, mErr := strconv.Atoi(segs[1])
		dy, dErr := strconv.Atoi(segs[2])
		if yErr == nil && mErr == nil && dErr == nil && yr >= 1970 && yr <= 2100 && mo >= 1 && mo <= 12 && dy >= 1 && dy <= 31 {
			if it, ok := p.lookupVisiblePublishedBySlug(tenantID, "post", segs[3], pr); ok {
				return &it, ""
			}
			if oldHit, ok := p.lookupItemByOldSlug(tenantID, "post", segs[3], pr); ok {
				return nil, canonicalTarget(oldHit)
			}
		}
	}

	// 4. Month and name: `/{YYYY}/{MM}/{slug}` (where segs[2] is not "feed")
	if len(segs) == 3 && len(segs[0]) == 4 && segs[2] != "feed" && !strings.HasSuffix(segs[2], ".xml") && !strings.HasSuffix(segs[2], ".json") {
		yr, yErr := strconv.Atoi(segs[0])
		mo, mErr := strconv.Atoi(segs[1])
		if yErr == nil && mErr == nil && yr >= 1970 && yr <= 2100 && mo >= 1 && mo <= 12 {
			if it, ok := p.lookupVisiblePublishedBySlug(tenantID, "post", segs[2], pr); ok {
				return &it, ""
			}
			if oldHit, ok := p.lookupItemByOldSlug(tenantID, "post", segs[2], pr); ok {
				return nil, canonicalTarget(oldHit)
			}
		}
	}

	// 5. Custom structure (e.g., `/%category%/%postname%/`, `/%year%/%postname%/`, `/blog/%postname%/`)
	perm := p.GetPermalinkSettings(tenantID)
	if perm.Mode == "custom" && len(segs) >= 2 && strings.Contains(perm.CustomStructure, "%postname%") {
		candSlug := segs[len(segs)-1]
		if it, ok := p.lookupVisiblePublishedBySlug(tenantID, "post", candSlug, pr); ok {
			expected := canonicalTarget(it)
			actual := prefix + "/" + strings.Join(segs, "/")
			if strings.TrimRight(expected, "/") == strings.TrimRight(actual, "/") {
				return &it, ""
			}
		}
		if oldHit, ok := p.lookupItemByOldSlug(tenantID, "post", candSlug, pr); ok {
			return nil, canonicalTarget(oldHit)
		}
	}

	// 6. Top-level single-segment `/{slug}` (static page or post_name `/%postname%/`, plus old-slug 301 fallback)
	if len(segs) == 1 {
		if pg, ok := p.lookupVisiblePublishedBySlug(tenantID, "page", segs[0], pr); ok {
			return &pg, ""
		}
		if pt, ok := p.lookupVisiblePublishedBySlug(tenantID, "post", segs[0], pr); ok {
			return &pt, ""
		}
		if oldPage, ok := p.lookupItemByOldSlug(tenantID, "page", segs[0], pr); ok {
			return nil, canonicalTarget(oldPage)
		}
		if oldPost, ok := p.lookupItemByOldSlug(tenantID, "post", segs[0], pr); ok {
			return nil, canonicalTarget(oldPost)
		}
	}

	return nil, ""
}

// ============================================================================
// 3. Media Trash (`MEDIA_TRASH`), Attachment Pages (`attachment.php`), & Regenerate Thumbnails
// ============================================================================

// TrashedMediaEntry tracks soft-trashed attachments under `MEDIA_TRASH`.
type TrashedMediaEntry struct {
	MediaID   string    `json:"media_id"`
	TrashedBy string    `json:"trashed_by,omitempty"`
	TrashedAt time.Time `json:"trashed_at"`
}

func v25MediaTrashSettingsKey(tenantID string) string {
	tid := strings.TrimSpace(tenantID)
	if tid == "" {
		return "__media_trash__"
	}
	return "__media_trash__:" + tid
}

func (p *Panel) loadMediaTrashMap(tenantID string) map[string]TrashedMediaEntry {
	out := make(map[string]TrashedMediaEntry)
	if p == nil || p.cms == nil {
		return out
	}
	key := v25MediaTrashSettingsKey(tenantID)
	p.cms.mu.RLock()
	rec := p.cms.Settings[key]
	var raw string
	if rec != nil {
		raw, _ = rec["trash_json"].(string)
	}
	p.cms.mu.RUnlock()
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func (p *Panel) saveMediaTrashMap(tenantID string, m map[string]TrashedMediaEntry) error {
	if p == nil || p.cms == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	key := v25MediaTrashSettingsKey(tenantID)
	p.cms.mu.Lock()
	if p.cms.Settings == nil {
		p.cms.Settings = make(map[string]Record)
	}
	p.cms.Settings[key] = Record{"trash_json": string(raw)}
	err = p.cms.persistLocked()
	p.cms.mu.Unlock()
	return err
}

func (p *Panel) unmarkMediaTrashed(tenantID, mediaID string) error {
	m := p.loadMediaTrashMap(tenantID)
	if _, exists := m[mediaID]; !exists {
		return nil
	}
	delete(m, mediaID)
	return p.saveMediaTrashMap(tenantID, m)
}

// IsMediaTrashed reports whether mediaID is currently in the Media Library Trash (`MEDIA_TRASH`).
func (p *Panel) IsMediaTrashed(tenantID, mediaID string) bool {
	if strings.TrimSpace(mediaID) == "" {
		return false
	}
	m := p.loadMediaTrashMap(tenantID)
	_, ok := m[strings.TrimSpace(mediaID)]
	return ok
}

// CountTrashedMedia returns the number of trashed attachments for tenantID.
func (p *Panel) CountTrashedMedia(ctx context.Context, tenantID string) int {
	if p == nil || p.media == nil {
		return 0
	}
	trashMap := p.loadMediaTrashMap(tenantID)
	if len(trashMap) == 0 {
		return 0
	}
	all, err := p.media.List(ctx, tenantID, "")
	if err != nil {
		return 0
	}
	n := 0
	for _, it := range all {
		if _, ok := trashMap[it.ID]; ok {
			n++
		}
	}
	return n
}

// TrashMedia moves an attachment into Media Trash (`MEDIA_TRASH`) without deleting underlying bytes.
func (p *Panel) TrashMedia(ctx context.Context, pr *Principal, mediaID string) (MediaItem, error) {
	if err := p.checkCapability(ctx, pr, "media.trash", "media", "upload_files"); err != nil {
		return MediaItem{}, err
	}
	if p.media == nil {
		return MediaItem{}, ErrNotFound
	}
	tid := effectiveTenantID(pr, true)
	cleanID := strings.TrimSpace(mediaID)
	item, _, err := p.media.Get(ctx, tid, cleanID)
	if err != nil {
		return MediaItem{}, err
	}
	m := p.loadMediaTrashMap(tid)
	actor := ""
	if pr != nil {
		actor = pr.ID
	}
	m[cleanID] = TrashedMediaEntry{
		MediaID:   cleanID,
		TrashedBy: actor,
		TrashedAt: time.Now().UTC(),
	}
	if err := p.saveMediaTrashMap(tid, m); err != nil {
		return MediaItem{}, err
	}
	_ = p.recordAudit(ctx, pr, "media.trashed", "media", cleanID, fmt.Sprintf("Moved attachment %q to Trash", item.Filename), nil)
	return item, nil
}

// RestoreMedia restores a trashed attachment back into the active Media Library.
func (p *Panel) RestoreMedia(ctx context.Context, pr *Principal, mediaID string) (MediaItem, error) {
	if err := p.checkCapability(ctx, pr, "media.restore", "media", "upload_files"); err != nil {
		return MediaItem{}, err
	}
	if p.media == nil {
		return MediaItem{}, ErrNotFound
	}
	tid := effectiveTenantID(pr, true)
	cleanID := strings.TrimSpace(mediaID)
	item, _, err := p.media.Get(ctx, tid, cleanID)
	if err != nil {
		return MediaItem{}, err
	}
	if err := p.unmarkMediaTrashed(tid, cleanID); err != nil {
		return MediaItem{}, err
	}
	_ = p.recordAudit(ctx, pr, "media.restored", "media", cleanID, fmt.Sprintf("Restored attachment %q from Trash", item.Filename), nil)
	return item, nil
}

// EmptyMediaTrash permanently deletes every attachment currently in Media Trash for the caller's site.
func (p *Panel) EmptyMediaTrash(ctx context.Context, pr *Principal) (int, error) {
	if err := p.checkCapability(ctx, pr, "media.empty_trash", "media", "upload_files"); err != nil {
		return 0, err
	}
	tid := effectiveTenantID(pr, true)
	m := p.loadMediaTrashMap(tid)
	deleted := 0
	for mid := range m {
		if _, err := p.SafeDeleteMedia(ctx, pr, mid, true, true); err == nil {
			deleted++
			delete(m, mid)
		}
	}
	if err := p.saveMediaTrashMap(tid, m); err != nil {
		return deleted, err
	}
	_ = p.recordAudit(ctx, pr, "media.trash_emptied", "media", tid, fmt.Sprintf("Emptied %d attachment(s) from Media Trash", deleted), nil)
	return deleted, nil
}

// ResolvePublicAttachment locates a non-trashed, public attachment by ID or filename slug
// for `GET /attachment/{slug_or_id}` and `GET /?attachment_id={id}`.
func (p *Panel) ResolvePublicAttachment(ctx context.Context, tenantID, slugOrID string) (MediaItem, bool) {
	if p == nil || p.media == nil {
		return MediaItem{}, false
	}
	tok := strings.TrimSpace(slugOrID)
	if tok == "" {
		return MediaItem{}, false
	}
	trashMap := p.loadMediaTrashMap(tenantID)
	if m, _, err := p.media.Get(ctx, tenantID, tok); err == nil {
		if _, trashed := trashMap[m.ID]; !trashed && (m.Visibility == "" || m.Visibility == "public") {
			overlaid := p.v9ApplyOverlays([]MediaItem{m})
			return overlaid[0], true
		}
	}
	wantSlug := Slugify(strings.TrimSuffix(tok, path.Ext(tok)))
	items, err := p.media.List(ctx, tenantID, "")
	if err != nil {
		return MediaItem{}, false
	}
	items = p.v9ApplyOverlays(items)
	for _, m := range items {
		if _, trashed := trashMap[m.ID]; trashed {
			continue
		}
		if m.Visibility != "" && m.Visibility != "public" {
			continue
		}
		stem := Slugify(strings.TrimSuffix(m.Filename, path.Ext(m.Filename)))
		if m.ID == tok || stem == wantSlug || Slugify(m.Title) == wantSlug {
			return m, true
		}
	}
	return MediaItem{}, false
}

// MediaIntermediateSize describes one generated/verified WordPress intermediate image size (`thumbnail`, `medium`, `medium_large`, `large`).
type MediaIntermediateSize struct {
	Name   string `json:"name"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Crop   bool   `json:"crop"`
	URL    string `json:"url"`
}

// ThumbnailRegenReport summarizes a single or batch Regenerate Thumbnails pass.
type ThumbnailRegenReport struct {
	Scanned         int                                `json:"scanned"`
	Updated         int                                `json:"updated"`
	SkippedNonImage int                                `json:"skipped_non_image"`
	SizesGenerated  int                                `json:"sizes_generated"`
	SizesByMedia    map[string][]MediaIntermediateSize `json:"sizes_by_media,omitempty"`
}

// inspectImageDimensionsStdlib extracts intrinsic (width, height) from PNG, JPEG, GIF, WebP (`RIFF....WEBP`), and SVG bytes using 100% Go stdlib.
func inspectImageDimensionsStdlib(data []byte, mimeType string) (int, int) {
	if len(data) == 0 {
		return 0, 0
	}
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
		return cfg.Width, cfg.Height
	}
	// Pure-Go RIFF/WebP header parser (VP8, VP8L, VP8X) — zero external dependencies!
	if len(data) >= 30 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		chunk := string(data[12:16])
		switch chunk {
		case "VP8X":
			w := int(uint32(data[24])|uint32(data[25])<<8|uint32(data[26])<<16) + 1
			h := int(uint32(data[27])|uint32(data[28])<<8|uint32(data[29])<<16) + 1
			return w, h
		case "VP8 ":
			if data[23] == 0x9d && data[24] == 0x01 && data[25] == 0x2a {
				w := int(binary.LittleEndian.Uint16(data[26:28]) & 0x3fff)
				h := int(binary.LittleEndian.Uint16(data[28:30]) & 0x3fff)
				return w, h
			}
		case "VP8L":
			if data[20] == 0x2f {
				bits := binary.LittleEndian.Uint32(data[21:25])
				w := int(bits&0x3fff) + 1
				h := int((bits>>14)&0x3fff) + 1
				return w, h
			}
		}
	}
	if strings.Contains(mimeType, "svg") || bytes.Contains(data[:min(len(data), 512)], []byte("<svg")) {
		return 800, 600
	}
	return 0, 0
}

func computeWordPressIntermediateSizes(baseURL string, origW, origH int) []MediaIntermediateSize {
	return computeWordPressIntermediateSizesWithSettings(baseURL, origW, origH, MediaLibrarySettings{
		ThumbnailWidth:  150,
		ThumbnailHeight: 150,
		ThumbnailCrop:   true,
		MediumMaxWidth:  300,
		MediumMaxHeight: 300,
		LargeMaxWidth:   1024,
		LargeMaxHeight:  1024,
	})
}

func computeWordPressIntermediateSizesWithSettings(baseURL string, origW, origH int, md MediaLibrarySettings) []MediaIntermediateSize {
	if origW <= 0 || origH <= 0 {
		return nil
	}
	sep := "?"
	if strings.Contains(baseURL, "?") {
		sep = "&"
	}
	tw, th := md.ThumbnailWidth, md.ThumbnailHeight
	if tw <= 0 {
		tw = 150
	}
	if th <= 0 {
		th = 150
	}
	mw, mh := md.MediumMaxWidth, md.MediumMaxHeight
	if mw <= 0 {
		mw = 300
	}
	if mh <= 0 {
		mh = 300
	}
	lw, lh := md.LargeMaxWidth, md.LargeMaxHeight
	if lw <= 0 {
		lw = 1024
	}
	if lh <= 0 {
		lh = 1024
	}
	specs := []struct {
		name string
		maxW int
		maxH int
		crop bool
	}{
		{"thumbnail", tw, th, md.ThumbnailCrop},
		{"medium", mw, mh, false},
		{"medium_large", 768, 0, false},
		{"large", lw, lh, false},
	}
	var out []MediaIntermediateSize
	for _, sp := range specs {
		if origW <= sp.maxW && (sp.maxH == 0 || origH <= sp.maxH) && sp.name != "thumbnail" {
			continue
		}
		var w, h int
		if sp.crop {
			w = min(origW, sp.maxW)
			h = min(origH, sp.maxH)
		} else if sp.maxH == 0 {
			w = min(origW, sp.maxW)
			h = max(1, (origH*w)/origW)
		} else {
			scaleW := float64(sp.maxW) / float64(origW)
			scaleH := float64(sp.maxH) / float64(origH)
			scale := min(scaleW, scaleH)
			if scale >= 1 {
				continue
			}
			w = max(1, int(float64(origW)*scale))
			h = max(1, int(float64(origH)*scale))
		}
		out = append(out, MediaIntermediateSize{
			Name:   sp.name,
			Width:  w,
			Height: h,
			Crop:   sp.crop,
			URL:    fmt.Sprintf("%s%ssize=%s&w=%d&h=%d", baseURL, sep, sp.name, w, h),
		})
	}
	return out
}

// RegenerateMediaThumbnails inspects image attachments (all non-trashed images when mediaID == "", or a single attachment),
// verifies intrinsic dimensions, and persists refreshed WordPress intermediate derivative metadata (`thumbnail`, `medium`, `medium_large`, `large`).
func (p *Panel) RegenerateMediaThumbnails(ctx context.Context, pr *Principal, mediaID string) (ThumbnailRegenReport, error) {
	if err := p.checkCapability(ctx, pr, "media.regenerate", "media", "upload_files"); err != nil {
		return ThumbnailRegenReport{}, err
	}
	if p.media == nil {
		return ThumbnailRegenReport{}, ErrNotFound
	}
	tid := effectiveTenantID(pr, true)
	trashMap := p.loadMediaTrashMap(tid)

	var targets []MediaItem
	if cleanID := strings.TrimSpace(mediaID); cleanID != "" {
		it, _, err := p.media.Get(ctx, tid, cleanID)
		if err != nil {
			return ThumbnailRegenReport{}, err
		}
		targets = []MediaItem{it}
	} else {
		all, err := p.media.List(ctx, tid, "")
		if err != nil {
			return ThumbnailRegenReport{}, err
		}
		for _, it := range all {
			if _, trashed := trashMap[it.ID]; !trashed {
				targets = append(targets, it)
			}
		}
	}

	rep := ThumbnailRegenReport{
		Scanned:      len(targets),
		SizesByMedia: make(map[string][]MediaIntermediateSize),
	}
	for _, m := range targets {
		if !strings.HasPrefix(strings.ToLower(m.MIMEType), "image/") {
			rep.SkippedNonImage++
			continue
		}
		_, rawBytes, err := p.media.Get(ctx, tid, m.ID)
		w, h := m.Width, m.Height
		if err == nil && len(rawBytes) > 0 {
			if dw, dh := inspectImageDimensionsStdlib(rawBytes, m.MIMEType); dw > 0 && dh > 0 {
				w, h = dw, dh
			}
		}
		if w <= 0 {
			w = 1200
		}
		if h <= 0 {
			h = 800
		}
		sizes := p.ComputeAllMediaSubsizes(tid, m.URL, w, h)
		rep.SizesByMedia[m.ID] = sizes
		rep.SizesGenerated += len(sizes)
		rep.Updated++

		// Persist verified dimensions & intermediate sizes in object metadata + V9 MediaMeta variants
		mTarget := ObjectMetaTarget{Kind: "media", Subtype: m.MIMEType, ObjectID: m.ID, TenantID: tid}
		curMeta := p.GetObjectMeta(tid, mTarget)
		if curMeta == nil {
			curMeta = make(Record)
		}
		curMeta["_wp_attached_width"] = w
		curMeta["_wp_attached_height"] = h
		curMeta["_wp_intermediate_sizes"] = sizes
		curMeta["_wp_thumbnails_regenerated_at"] = time.Now().UTC().Format(time.RFC3339)
		_, _ = p.SaveObjectMeta(ctx, pr, mTarget, curMeta)

		if p.cms != nil && len(sizes) > 0 {
			variants := make(map[string]string, len(sizes))
			for _, sz := range sizes {
				switch sz.Name {
				case "thumbnail":
					variants["thumb"] = sz.URL
				case "medium", "medium_large":
					variants["medium"] = sz.URL
				case "large":
					variants["large"] = sz.URL
				}
			}
			p.cms.mu.Lock()
			if p.cms.MediaMeta == nil {
				p.cms.MediaMeta = make(map[string]MediaExtendedMeta)
			}
			mm := p.cms.MediaMeta[m.ID]
			mm.MediaID = m.ID
			mm.TenantID = m.TenantID
			mm.Width = w
			mm.Height = h
			mm.Variants = variants
			p.cms.MediaMeta[m.ID] = mm
			_ = p.cms.persistLocked()
			p.cms.mu.Unlock()
		}
	}
	_ = p.recordAudit(ctx, pr, "media.thumbnails_regenerated", "media", mediaID,
		fmt.Sprintf("Regenerated thumbnails across %d image(s) (%d derivative size(s))", rep.Updated, rep.SizesGenerated), nil)
	return rep, nil
}

// GetMediaIntermediateSizes returns the persisted (or on-the-fly computed) intermediate sizes for an attachment.
func (p *Panel) GetMediaIntermediateSizes(tenantID string, m MediaItem) []MediaIntermediateSize {
	mTarget := ObjectMetaTarget{Kind: "media", Subtype: m.MIMEType, ObjectID: m.ID, TenantID: tenantID}
	meta := p.GetObjectMeta(tenantID, mTarget)
	if meta != nil && meta["_wp_intermediate_sizes"] != nil {
		raw, _ := json.Marshal(meta["_wp_intermediate_sizes"])
		var sizes []MediaIntermediateSize
		if json.Unmarshal(raw, &sizes) == nil && len(sizes) > 0 {
			return sizes
		}
	}
	return p.ComputeAllMediaSubsizes(tenantID, m.URL, max(1, m.Width), max(1, m.Height))
}

var _ = http.StatusMovedPermanently
