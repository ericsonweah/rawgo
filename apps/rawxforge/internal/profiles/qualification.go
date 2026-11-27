package profiles

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/ericsonweah/rawgo/apps/rawxforge/internal/domain"
)

// RequiredLifecycleStages enumerates the five lifecycle stages required for full target qualification.
var RequiredLifecycleStages = []string{"build", "start", "health", "update", "rollback"}

// Evidence classification constants.
const (
	EvidenceRealQualification = "real_framework_qualification"
	EvidenceFixtureOnly       = "fixture_only"
	EvidenceIncomplete        = "incomplete"
	EvidencePlaceholder       = "placeholder"
	EvidenceUnavailable       = "unavailable"
)

// QualificationCheck records an individual lifecycle check executed during target verification.
type QualificationCheck struct {
	Stage      string `json:"stage"`
	Status     string `json:"status"` // "passed", "failed", "skipped", "missing"
	Summary    string `json:"summary"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

// QualificationRecord captures recorded execution evidence for a specific (framework, profile, target) tuple.
type QualificationRecord struct {
	RecordID           string               `json:"record_id"`
	Framework          string               `json:"framework"`
	ProfileName        string               `json:"profile_name"`
	ProfileSchema      string               `json:"profile_schema"`
	ExtensionSchema    string               `json:"extension_schema"`
	TestedTarget       string               `json:"tested_target"`
	TargetOS           string               `json:"target_os"`
	TargetArch         string               `json:"target_arch"`
	EvidenceKind       string               `json:"evidence_kind"`
	Result             string               `json:"result"`
	FrameworkVersion   string               `json:"framework_version"`
	RuntimeVersion     string               `json:"runtime_version"`
	CompositionModes   []string             `json:"composition_modes,omitempty"`
	TransportsVerified []string             `json:"transports_verified,omitempty"`
	VerifiedAt         string               `json:"verified_at"`
	GitRevision        string               `json:"git_revision"`
	SuiteName          string               `json:"suite_name,omitempty"`
	Checks             []QualificationCheck `json:"checks"`
	Notes              string               `json:"notes,omitempty"`
}

// QualificationManifest is the versioned source of truth for recorded framework qualification evidence.
type QualificationManifest struct {
	SchemaVersion   string                `json:"schema_version"`
	ReportReference string                `json:"report_reference"`
	GeneratedAt     string                `json:"generated_at,omitempty"`
	Records         []QualificationRecord `json:"records"`
	SourcePath      string                `json:"-"`
	LoadError       string                `json:"-"`
}

// ProfileQualificationEvaluation summarizes the evidence-backed qualification state for a profile and target.
type ProfileQualificationEvaluation struct {
	Framework            string                `json:"framework"`
	ProfileName          string                `json:"profile_name"`
	EvaluatedTarget      string                `json:"evaluated_target"`
	IsQualified          bool                  `json:"is_qualified"`
	StatusCode           string                `json:"status_code"` // "qualified", "pending", "fixture_only", "incomplete", "placeholder", "unavailable", "failed", "custom_override"
	BadgeLabel           string                `json:"badge_label"` // "Qualified", "Qualification pending", "Fixture-only", "Incomplete evidence", "Placeholder", "Unavailable evidence", "Verification failed", "Custom profile override"
	BadgeTone            string                `json:"badge_tone"`  // "success", "warning", "info", "danger", "neutral"
	Summary              string                `json:"summary"`
	ReportReference      string                `json:"report_reference,omitempty"`
	MatchedRecord        *QualificationRecord  `json:"matched_record,omitempty"`
	LifecycleStageMatrix []QualificationCheck  `json:"lifecycle_stage_matrix"`
	MissingStages        []string              `json:"missing_stages,omitempty"`
	OtherVerifiedTargets []string              `json:"other_verified_targets,omitempty"`
	AllProfileRecords    []QualificationRecord `json:"all_profile_records,omitempty"`
}

// DeclaredScopeCount returns the authoritative declared scope of First Principle Lab frameworks (8).
func DeclaredScopeCount() int {
	return len(domain.AllFrameworks())
}

// EnabledCatalog filters the authoritative profile catalog to the configured selectable set.
// When restrict is false and filter is empty, all 8 catalog profiles are returned.
func EnabledCatalog(filter []string, restrict bool) []FrameworkContract {
	full := Catalog()
	if !restrict && len(filter) == 0 {
		return full
	}
	allowed := make(map[string]bool, len(filter))
	for _, raw := range filter {
		k := strings.ToLower(strings.TrimSpace(raw))
		if k == "" || k == "none" {
			continue
		}
		allowed[k] = true
	}
	if len(allowed) == 0 {
		return nil
	}
	var out []FrameworkContract
	for _, c := range full {
		if allowed[strings.ToLower(c.Framework)] || allowed[strings.ToLower(c.BaseProfile.Name)] {
			out = append(out, c)
		}
	}
	return out
}

// ParseEnabledProfilesEnv parses a comma-separated RAWXFORGE_ENABLED_PROFILES value.
// An empty string means unrestricted (all profiles enabled); "none" restricts to 0 profiles.
func ParseEnabledProfilesEnv(raw string) ([]string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	if strings.EqualFold(trimmed, "none") {
		return nil, true
	}
	parts := strings.Split(trimmed, ",")
	var out []string
	for _, p := range parts {
		clean := strings.ToLower(strings.TrimSpace(p))
		if clean != "" {
			out = append(out, clean)
		}
	}
	return out, true
}

// NormalizeTargetOS canonicalizes Linux distribution names and OS identifiers into Go target OS values.
func NormalizeTargetOS(osName string) string {
	switch strings.ToLower(strings.TrimSpace(osName)) {
	case "ubuntu", "debian", "linux", "alpine", "rhel", "rocky":
		return "linux"
	case "darwin", "macos", "osx":
		return "darwin"
	default:
		return strings.ToLower(strings.TrimSpace(osName))
	}
}

// FormatTarget normalizes and formats an os/arch target pair (e.g., "ubuntu" + "amd64" -> "linux/amd64").
func FormatTarget(osName, arch string) string {
	normOS := NormalizeTargetOS(osName)
	normArch := strings.ToLower(strings.TrimSpace(arch))
	if normOS == "" && normArch == "" {
		return "unassigned"
	}
	if normArch == "" {
		return normOS
	}
	if normOS == "" {
		return normArch
	}
	return normOS + "/" + normArch
}

// ParseTarget splits a "os/arch" target string into normalized OS and architecture components.
func ParseTarget(target string) (string, string) {
	clean := strings.TrimSpace(target)
	if clean == "" || strings.EqualFold(clean, "unassigned") {
		return "", ""
	}
	parts := strings.SplitN(clean, "/", 2)
	if len(parts) == 1 {
		return NormalizeTargetOS(parts[0]), ""
	}
	return NormalizeTargetOS(parts[0]), strings.ToLower(strings.TrimSpace(parts[1]))
}

// LoadQualificationManifest reads and validates a qualification evidence manifest JSON file.
// Missing files produce an empty manifest (causing profiles to report "Qualification pending" honestly);
// malformed JSON sets LoadError so the UI reports unavailable/corrupt evidence rather than silently claiming Qualified.
func LoadQualificationManifest(path string) QualificationManifest {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return QualificationManifest{}
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		if os.IsNotExist(err) {
			return QualificationManifest{SourcePath: clean}
		}
		return QualificationManifest{
			SourcePath: clean,
			LoadError:  fmt.Sprintf("unable to read qualification manifest: %v", err),
		}
	}
	var m QualificationManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return QualificationManifest{
			SourcePath: clean,
			LoadError:  fmt.Sprintf("invalid qualification manifest JSON: %v", err),
		}
	}
	m.SourcePath = clean
	return m
}

// EvaluateProfileQualification maps a framework deployment profile and target OS/arch against recorded execution evidence.
// "Qualified" is granted ONLY when a matching record exists for the current profile contract and target with
// evidence_kind == "real_framework_qualification", result == "passed", and passing checks across build, start, health, update, and rollback.
func EvaluateProfileQualification(
	contract FrameworkContract,
	manifest QualificationManifest,
	targetOS, targetArch string,
	customOverride bool,
) ProfileQualificationEvaluation {
	normTarget := FormatTarget(targetOS, targetArch)
	normOS, normArch := ParseTarget(normTarget)

	eval := ProfileQualificationEvaluation{
		Framework:       contract.Framework,
		ProfileName:     contract.BaseProfile.Name,
		EvaluatedTarget: normTarget,
		ReportReference: manifest.ReportReference,
	}

	if manifest.LoadError != "" {
		eval.StatusCode = "unavailable"
		eval.BadgeLabel = "Unavailable evidence"
		eval.BadgeTone = "danger"
		eval.Summary = manifest.LoadError
		eval.LifecycleStageMatrix = defaultMissingStageMatrix("Evidence manifest unreadable")
		return eval
	}

	var matched *QualificationRecord
	var otherVerified []string
	var profileRecords []QualificationRecord

	for i := range manifest.Records {
		rec := manifest.Records[i]
		if !strings.EqualFold(rec.Framework, contract.Framework) && !strings.EqualFold(rec.ProfileName, contract.BaseProfile.Name) {
			continue
		}
		profileRecords = append(profileRecords, rec)

		// Profile contract compatibility check: if profile name or schema version drifted, do not treat stale evidence as matching current profile.
		profileMatches := strings.EqualFold(rec.ProfileName, contract.BaseProfile.Name) &&
			(rec.ProfileSchema == "" || strings.EqualFold(rec.ProfileSchema, contract.BaseProfile.SchemaVersion)) &&
			(rec.ExtensionSchema == "" || strings.EqualFold(rec.ExtensionSchema, contract.ExtensionSchema))

		recOS := NormalizeTargetOS(rec.TargetOS)
		recArch := strings.ToLower(strings.TrimSpace(rec.TargetArch))
		if recOS == "" && rec.TestedTarget != "" {
			recOS, recArch = ParseTarget(rec.TestedTarget)
		}
		recTarget := FormatTarget(recOS, recArch)

		if profileMatches && recOS != "" && recOS == normOS && recArch == normArch {
			cp := rec
			matched = &cp
		} else if profileMatches && rec.EvidenceKind == EvidenceRealQualification && strings.EqualFold(rec.Result, "passed") && hasAllPassingStages(rec.Checks) {
			if recTarget != "unassigned" && !slices.Contains(otherVerified, recTarget) {
				otherVerified = append(otherVerified, recTarget)
			}
		}
	}

	eval.AllProfileRecords = profileRecords
	eval.OtherVerifiedTargets = otherVerified

	if customOverride {
		eval.StatusCode = "custom_override"
		eval.BadgeLabel = "Qualification pending"
		eval.BadgeTone = "warning"
		eval.Summary = fmt.Sprintf("Service overrides default %s build/entrypoint commands; custom target execution is not covered by baseline qualification.", contract.BaseProfile.Name)
		if matched != nil {
			eval.MatchedRecord = matched
			eval.LifecycleStageMatrix, _ = buildLifecycleMatrix(matched.Checks)
		} else {
			eval.LifecycleStageMatrix = defaultMissingStageMatrix("Custom command override requires target run")
		}
		return eval
	}

	if matched == nil {
		eval.StatusCode = "pending"
		eval.BadgeLabel = "Qualification pending"
		eval.BadgeTone = "warning"
		if normTarget == "unassigned" {
			eval.Summary = "No target host OS/arch selected yet; enroll or select a server target to evaluate qualification."
		} else if len(otherVerified) > 0 {
			eval.Summary = fmt.Sprintf("No recorded execution evidence for %s on %s (verified on %s).", contract.BaseProfile.Name, normTarget, strings.Join(otherVerified, ", "))
		} else {
			eval.Summary = fmt.Sprintf("No recorded execution evidence for %s on target %s.", contract.BaseProfile.Name, normTarget)
		}
		eval.LifecycleStageMatrix = defaultMissingStageMatrix("Not yet executed on " + normTarget)
		eval.MissingStages = slices.Clone(RequiredLifecycleStages)
		return eval
	}

	eval.MatchedRecord = matched
	matrix, missingStages := buildLifecycleMatrix(matched.Checks)
	eval.LifecycleStageMatrix = matrix
	eval.MissingStages = missingStages

	kind := strings.ToLower(strings.TrimSpace(matched.EvidenceKind))
	res := strings.ToLower(strings.TrimSpace(matched.Result))

	switch kind {
	case EvidencePlaceholder:
		eval.StatusCode = "placeholder"
		eval.BadgeLabel = "Placeholder evidence"
		eval.BadgeTone = "neutral"
		eval.Summary = fmt.Sprintf("Placeholder record on %s — real framework lifecycle execution is still required.", normTarget)
		return eval

	case EvidenceUnavailable:
		eval.StatusCode = "unavailable"
		eval.BadgeLabel = "Unavailable evidence"
		eval.BadgeTone = "neutral"
		eval.Summary = fmt.Sprintf("Execution evidence is marked unavailable for %s on %s.", contract.BaseProfile.Name, normTarget)
		return eval

	case EvidenceFixtureOnly:
		eval.StatusCode = "fixture_only"
		eval.BadgeLabel = "Fixture-only"
		eval.BadgeTone = "info"
		eval.Summary = fmt.Sprintf("Backed by synthetic/disposable fixture checks on %s; full real-framework qualification pending.", normTarget)
		return eval

	case EvidenceIncomplete:
		eval.StatusCode = "incomplete"
		eval.BadgeLabel = "Incomplete evidence"
		eval.BadgeTone = "warning"
		if len(missingStages) > 0 {
			eval.Summary = fmt.Sprintf("Incomplete verification on %s — missing passing stages: %s.", normTarget, strings.Join(missingStages, ", "))
		} else {
			eval.Summary = fmt.Sprintf("Recorded verification on %s is marked incomplete.", normTarget)
		}
		return eval
	}

	if res == "failed" {
		eval.StatusCode = "failed"
		eval.BadgeLabel = "Verification failed"
		eval.BadgeTone = "danger"
		eval.Summary = fmt.Sprintf("Recorded verification failed on %s (%s).", normTarget, matched.VerifiedAt)
		return eval
	}

	if kind == EvidenceRealQualification && res == "passed" && len(missingStages) == 0 {
		eval.IsQualified = true
		eval.StatusCode = "qualified"
		eval.BadgeLabel = "Qualified"
		eval.BadgeTone = "success"
		eval.Summary = fmt.Sprintf("Verified on %s (%s, rev %s) across build, start, health, update, and rollback.",
			normTarget, defaultQualStr(matched.VerifiedAt, "recorded"), defaultQualStr(matched.GitRevision, "local"))
		return eval
	}

	// Partial / missing stages fallback -> Incomplete evidence (never falsely "Qualified")
	eval.StatusCode = "incomplete"
	eval.BadgeLabel = "Incomplete evidence"
	eval.BadgeTone = "warning"
	if len(missingStages) > 0 {
		eval.Summary = fmt.Sprintf("Execution record on %s is missing passing stages: %s.", normTarget, strings.Join(missingStages, ", "))
	} else {
		eval.Summary = fmt.Sprintf("Execution record on %s has status %q (kind %q).", normTarget, matched.Result, matched.EvidenceKind)
	}
	return eval
}

func hasAllPassingStages(checks []QualificationCheck) bool {
	_, missing := buildLifecycleMatrix(checks)
	return len(missing) == 0
}

func buildLifecycleMatrix(checks []QualificationCheck) ([]QualificationCheck, []string) {
	byStage := make(map[string]QualificationCheck, len(checks))
	for _, c := range checks {
		byStage[strings.ToLower(strings.TrimSpace(c.Stage))] = c
	}
	matrix := make([]QualificationCheck, 0, len(RequiredLifecycleStages))
	var missing []string
	for _, stage := range RequiredLifecycleStages {
		if got, ok := byStage[stage]; ok {
			matrix = append(matrix, got)
			if !strings.EqualFold(strings.TrimSpace(got.Status), "passed") {
				missing = append(missing, stage)
			}
		} else {
			matrix = append(matrix, QualificationCheck{
				Stage:   stage,
				Status:  "missing",
				Summary: "Not included in recorded verification run",
			})
			missing = append(missing, stage)
		}
	}
	return matrix, missing
}

func defaultMissingStageMatrix(reason string) []QualificationCheck {
	out := make([]QualificationCheck, 0, len(RequiredLifecycleStages))
	for _, stage := range RequiredLifecycleStages {
		out = append(out, QualificationCheck{
			Stage:   stage,
			Status:  "pending",
			Summary: reason,
		})
	}
	return out
}

func defaultQualStr(s, fb string) string {
	if strings.TrimSpace(s) == "" {
		return fb
	}
	return strings.TrimSpace(s)
}
