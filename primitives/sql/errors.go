package rawsql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// ErrorKind classifies SQL persistence failures so callers can distinguish
// configuration mistakes, authentication/TLS rejections, pool exhaustion,
// network timeouts, server cancellations, deadlocks/serialization conflicts,
// lock timeouts, constraint violations, and ambiguous commit/write outcomes.
type ErrorKind string

const (
	KindUnknown          ErrorKind = "unknown"
	KindConfig           ErrorKind = "config"
	KindAuth             ErrorKind = "auth"
	KindTLS              ErrorKind = "tls"
	KindConnect          ErrorKind = "connect"
	KindPoolTimeout      ErrorKind = "pool_timeout"
	KindNetworkTimeout   ErrorKind = "network_timeout"
	KindCanceled         ErrorKind = "canceled"
	KindDeadlock         ErrorKind = "deadlock"
	KindSerialization    ErrorKind = "serialization"
	KindLockTimeout      ErrorKind = "lock_timeout"
	KindConstraint       ErrorKind = "constraint"
	KindNotFound         ErrorKind = "not_found"
	KindSyntax           ErrorKind = "syntax"
	KindProtocol         ErrorKind = "protocol"
	KindUncertainOutcome ErrorKind = "uncertain_outcome"
	KindUnsupported      ErrorKind = "unsupported"
	KindSafetyGuard      ErrorKind = "safety_guard"
	KindMapping          ErrorKind = "mapping"
	KindMigration        ErrorKind = "migration"
	KindChecksumDrift    ErrorKind = "checksum_drift"
	KindDirtyMigration   ErrorKind = "dirty_migration"
)

// Standard sentinel errors for errors.Is checks across rawgo-sql and database/sql.
var (
	// ErrNoRows aliases database/sql.ErrNoRows for seamless standard-library interoperability.
	ErrNoRows = sql.ErrNoRows

	// ErrClosedHandle indicates an operation was attempted on a closed rawgo-sql handle.
	ErrClosedHandle = errors.New("rawsql: handle is closed")

	// ErrUncertainCommit indicates that COMMIT was sent (or interrupted during transmission)
	// and the client cannot confirm whether the server committed or rolled back the transaction.
	// Callers MUST NOT treat ErrUncertainCommit as a confirmed rollback.
	ErrUncertainCommit = errors.New("rawsql: transaction commit outcome is uncertain")

	// ErrUncertainExec indicates that a mutating statement was transmitted (or partially
	// transmitted) before a transport failure or cancellation prevented a definitive response.
	ErrUncertainExec = errors.New("rawsql: statement execution outcome is uncertain")

	// ErrUnsafeUnrestrictedWrite rejects an UPDATE or DELETE query built without a WHERE
	// clause unless AllowUnrestricted() was explicitly invoked on the builder.
	ErrUnsafeUnrestrictedWrite = errors.New("rawsql: unrestricted UPDATE/DELETE blocked without explicit AllowUnrestricted()")

	// ErrUnsupportedFeature indicates that the active SQL dialect or backend does not
	// support the requested clause or capability (for example, INSERT ... RETURNING on MySQL 8.4).
	ErrUnsupportedFeature = errors.New("rawsql: feature is not supported by dialect")

	// ErrUnsupportedIsolation indicates that the requested sql.IsolationLevel or read-only
	// transaction option is not supported by the backend.
	ErrUnsupportedIsolation = errors.New("rawsql: transaction isolation or option is not supported by backend")

	// ErrInvalidIdentifier rejects empty, control-character, NUL-containing, or malformed SQL identifiers.
	ErrInvalidIdentifier = errors.New("rawsql: invalid SQL identifier")

	// ErrDuplicateColumn rejects result sets containing duplicate column names when mapping structs/maps.
	ErrDuplicateColumn = errors.New("rawsql: duplicate column name in result set")

	// ErrUnmappedColumn rejects result sets containing columns with no matching struct destination field
	// unless ScanOptions.AllowUnmappedColumns is explicitly enabled.
	ErrUnmappedColumn = errors.New("rawsql: unmapped column in result set")

	// ErrNullValue rejects scanning a SQL NULL into a non-nullable Go destination.
	ErrNullValue = errors.New("rawsql: cannot scan NULL into non-nullable destination")

	// ErrOverflow rejects integer conversions that exceed the target Go integer type's bounds.
	ErrOverflow = errors.New("rawsql: numeric value overflows destination type")

	// ErrPrecisionLoss rejects silent conversion of exact DECIMAL/NUMERIC values into binary
	// floating-point types unless explicitly permitted.
	ErrPrecisionLoss = errors.New("rawsql: exact decimal conversion to float rejected to prevent precision loss")

	// ErrChecksumMismatch indicates an already-applied migration's SQL content changed.
	ErrChecksumMismatch = errors.New("rawsql: applied migration checksum does not match source")

	// ErrMigrationDirty indicates a previous migration left the database in an interrupted or
	// uncertain state requiring explicit operator inspection and resolution before continuing.
	ErrMigrationDirty = errors.New("rawsql: schema migration history is in a dirty/uncertain state")

	// ErrMigrationLockTimeout indicates another migration runner held the advisory migration lock
	// past the configured lock acquisition timeout.
	ErrMigrationLockTimeout = errors.New("rawsql: timed out waiting for schema migration lock")

	// ErrIrreversibleMigration indicates a downward migration is marked irreversible or has no DownSQL.
	ErrIrreversibleMigration = errors.New("rawsql: migration is irreversible")

	// ErrNotFound aliases database/sql.ErrNoRows so ORM and SQL callers can check either sentinel.
	ErrNotFound = sql.ErrNoRows

	// ErrMultipleRows indicates Sole(ctx) matched more than one row when at most one was expected.
	ErrMultipleRows = errors.New("rawsql: query returned more than one row for Sole()")

	// ErrQueryBudgetExceeded indicates an operation or preload exceeded the active WithQueryBudget limit.
	ErrQueryBudgetExceeded = errors.New("rawsql: query budget exceeded")

	// ErrMassAssignmentBlocked indicates an untrusted update map attempted to set a guarded or unallowed column.
	ErrMassAssignmentBlocked = errors.New("rawsql: column is not allowed for mass assignment")

	// ErrPartialModelWrite indicates a full-model replace was attempted on a partially projected struct.
	ErrPartialModelWrite = errors.New("rawsql: refusing full-model write from partially projected struct; use Patch or UpdateColumns")

	// ErrOptimisticLockFailed indicates a versioned update matched 0 rows because the record was modified or deleted concurrently.
	ErrOptimisticLockFailed = errors.New("rawsql: optimistic lock version conflict")

	// ErrCrossTenantAccess indicates a read, write, or association crossed the active tenant scope.
	ErrCrossTenantAccess = errors.New("rawsql: operation violates tenant isolation scope")

	// ErrMissingTenantScope indicates a tenant-scoped model required a tenant ID that was not provided.
	ErrMissingTenantScope = errors.New("rawsql: tenant scope is required for this model operation")

	// ErrDisallowedSort indicates an untrusted sort column or direction was rejected by OrderByAllowed.
	ErrDisallowedSort = errors.New("rawsql: sort column or direction is not in the allowed list")

	// ErrInvalidCursor indicates a keyset pagination cursor is malformed or does not match the query's sort signature.
	ErrInvalidCursor = errors.New("rawsql: invalid or mismatched keyset pagination cursor")

	// ErrMissingRelationKey indicates a projection omitted the foreign or owner key required to link an eager-loaded relation.
	ErrMissingRelationKey = errors.New("rawsql: projection omits key required for eager-loaded relation")

	// ErrAmbiguousRelationLimit indicates Limit() was called directly on a multi-parent preload instead of PerParentLimit().
	ErrAmbiguousRelationLimit = errors.New("rawsql: ambiguous Limit() on preload query; use PerParentLimit(n) for per-parent semantics or GlobalLimit(n)")

	// ErrStopChunk may be returned by a ChunkById or Stream callback to stop iteration cleanly without error.
	ErrStopChunk = errors.New("rawsql: stop chunk iteration")

	// ErrAfterCommitFailed indicates the database transaction committed durably, but a post-commit callback failed.
	ErrAfterCommitFailed = errors.New("rawsql: transaction committed, but an AfterCommit callback returned an error")
)

// AfterCommitError reports that a database transaction committed durably (Committed == true),
// while one or more registered OnAfterCommit callbacks failed afterward.
type AfterCommitError struct {
	Committed bool
	Cause     error
}

func (e *AfterCommitError) Error() string {
	if e == nil {
		return "<nil>"
	}
	return fmt.Sprintf("rawsql: transaction committed (committed=%v), after-commit callback failed: %v", e.Committed, e.Cause)
}

func (e *AfterCommitError) Unwrap() error {
	if e == nil {
		return nil
	}
	return errors.Join(ErrAfterCommitFailed, e.Cause)
}

// ServerErrorer may be implemented by database driver errors (including rawgo-sql's
// own MySQL/MariaDB and PostgreSQL drivers) to expose native database error details
// without requiring cross-package coupling.
type ServerErrorer interface {
	SQLStateCode() string
	VendorErrorCode() int
	IsUncertainWireOutcome() bool
	ErrorCategory() string
}

// Error is rawgo-sql's structured, secret-redacted persistence error.
// It preserves standard errors.Is and errors.As unwrapping while exposing
// SQLSTATE, vendor numeric error codes, operation context, and outcome certainty.
type Error struct {
	Kind           ErrorKind
	Operation      string
	Dialect        string
	SQLState       string
	VendorCode     int
	RedactedTarget string
	Uncertain      bool
	Message        string
	Sentinel       error
	Cause          error
}

// Error formats a concise, redacted diagnostic string. Secrets in wrapped causes
// are sanitized so accidental fmt.Println(err) or log output never leaks credentials.
func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	var b strings.Builder
	b.WriteString("rawsql")
	if e.Operation != "" {
		b.WriteByte(' ')
		b.WriteString(e.Operation)
	}
	if e.Kind != "" && e.Kind != KindUnknown {
		b.WriteString(" [")
		b.WriteString(string(e.Kind))
		if e.Uncertain {
			b.WriteString(",uncertain")
		}
		b.WriteByte(']')
	} else if e.Uncertain {
		b.WriteString(" [uncertain]")
	}
	if e.SQLState != "" || e.VendorCode != 0 {
		b.WriteString(" (")
		if e.SQLState != "" {
			b.WriteString("SQLSTATE ")
			b.WriteString(e.SQLState)
			if e.VendorCode != 0 {
				b.WriteString(", ")
			}
		}
		if e.VendorCode != 0 {
			fmt.Fprintf(&b, "code %d", e.VendorCode)
		}
		b.WriteByte(')')
	}
	if e.RedactedTarget != "" {
		b.WriteString(" target=")
		b.WriteString(e.RedactedTarget)
	}
	b.WriteString(": ")
	if e.Message != "" {
		b.WriteString(SanitizeText(e.Message))
		if e.Cause != nil {
			causeText := SanitizeText(e.Cause.Error())
			if causeText != "" && !strings.Contains(e.Message, causeText) {
				b.WriteString(": ")
				b.WriteString(causeText)
			}
		}
	} else if e.Cause != nil {
		b.WriteString(SanitizeText(e.Cause.Error()))
	} else if e.Sentinel != nil {
		b.WriteString(e.Sentinel.Error())
	} else {
		b.WriteString("database error")
	}
	return b.String()
}

// Unwrap returns both Sentinel and Cause so errors.Is and errors.As work seamlessly
// across standard-library errors (context.Canceled, context.DeadlineExceeded, sql.ErrNoRows),
// rawgo-sql sentinels, and underlying driver errors.
func (e *Error) Unwrap() []error {
	if e == nil {
		return nil
	}
	switch {
	case e.Sentinel != nil && e.Cause != nil && e.Sentinel != e.Cause:
		return []error{e.Sentinel, e.Cause}
	case e.Sentinel != nil:
		return []error{e.Sentinel}
	case e.Cause != nil:
		return []error{e.Cause}
	default:
		return nil
	}
}

// IsUncertainOutcome reports whether err represents an operation or commit whose
// server-side completion could not be confirmed (for example, socket disconnect
// or deadline expiration after sending COMMIT or a mutating statement).
func IsUncertainOutcome(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrUncertainCommit) || errors.Is(err, ErrUncertainExec) {
		return true
	}
	var re *Error
	if errors.As(err, &re) && re.Uncertain {
		return true
	}
	var se ServerErrorer
	if errors.As(err, &se) && se.IsUncertainWireOutcome() {
		return true
	}
	return false
}

// IsTransientConflict reports whether err is a definite deadlock or serialization
// failure where the database aborted the transaction without committing it, making
// an explicitly idempotent transaction callback eligible for bounded retry.
// Uncertain outcomes NEVER return true.
func IsTransientConflict(err error) bool {
	if err == nil || IsUncertainOutcome(err) {
		return false
	}
	k := ClassifyKind(err)
	return k == KindDeadlock || k == KindSerialization
}

// ClassifyKind extracts or infers the ErrorKind for err.
func ClassifyKind(err error) ErrorKind {
	if err == nil {
		return KindUnknown
	}
	var re *Error
	if errors.As(err, &re) && re.Kind != "" && re.Kind != KindUnknown {
		return re.Kind
	}
	if errors.Is(err, sql.ErrNoRows) {
		return KindNotFound
	}
	if errors.Is(err, ErrUncertainCommit) || errors.Is(err, ErrUncertainExec) {
		return KindUncertainOutcome
	}
	if errors.Is(err, ErrUnsafeUnrestrictedWrite) {
		return KindSafetyGuard
	}
	if errors.Is(err, ErrUnsupportedFeature) || errors.Is(err, ErrUnsupportedIsolation) {
		return KindUnsupported
	}
	if errors.Is(err, ErrChecksumMismatch) {
		return KindChecksumDrift
	}
	if errors.Is(err, ErrMigrationDirty) {
		return KindDirtyMigration
	}
	if errors.Is(err, ErrMigrationLockTimeout) {
		return KindLockTimeout
	}

	var se ServerErrorer
	if errors.As(err, &se) {
		if se.IsUncertainWireOutcome() {
			return KindUncertainOutcome
		}
		if kind := classifyCodes(se.SQLStateCode(), se.VendorErrorCode(), se.ErrorCategory()); kind != KindUnknown {
			return kind
		}
	}

	if errors.Is(err, context.Canceled) {
		return KindCanceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return KindNetworkTimeout
	}
	return KindUnknown
}

func classifyCodes(sqlState string, vendorCode int, category string) ErrorKind {
	switch category {
	case "auth":
		return KindAuth
	case "tls":
		return KindTLS
	case "connect":
		return KindConnect
	case "protocol":
		return KindProtocol
	case "timeout":
		return KindNetworkTimeout
	case "canceled":
		return KindCanceled
	case "deadlock":
		return KindDeadlock
	case "serialization":
		return KindSerialization
	case "constraint":
		return KindConstraint
	case "config":
		return KindConfig
	case "unsupported":
		return KindUnsupported
	}

	// MySQL / MariaDB vendor error codes
	switch vendorCode {
	case 1044, 1045, 1698, 1251:
		return KindAuth
	case 1213:
		return KindDeadlock
	case 1205:
		return KindLockTimeout
	case 1317, 1969, 3024:
		return KindCanceled
	case 1062, 1048, 1451, 1452, 3819, 4025:
		return KindConstraint
	case 1064, 1146, 1054:
		return KindSyntax
	}

	// Standard / PostgreSQL / MySQL 5-char SQLSTATE classes
	switch sqlState {
	case "40P01":
		return KindDeadlock
	case "40001":
		// Note: MySQL 1213 deadlock also carries SQLSTATE 40001, handled above as KindDeadlock.
		return KindSerialization
	case "55P03":
		return KindLockTimeout
	case "57014", "70100":
		return KindCanceled
	case "57P01", "57P02", "57P03":
		return KindConnect
	case "28000", "28P01":
		return KindAuth
	}
	if len(sqlState) >= 2 {
		switch sqlState[:2] {
		case "23":
			return KindConstraint
		case "28":
			return KindAuth
		case "42":
			return KindSyntax
		case "08":
			return KindConnect
		case "0A":
			return KindUnsupported
		}
	}
	return KindUnknown
}

// WrapError wraps err into a structured *Error if not already wrapped with the same operation,
// preserving native SQLSTATE, vendor error codes, uncertain-outcome flags, and redacting targets.
func WrapError(op, dialect, redactedTarget string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return &Error{
			Kind:           KindNotFound,
			Operation:      op,
			Dialect:        dialect,
			RedactedTarget: redactedTarget,
			Message:        "no rows in result set",
			Sentinel:       sql.ErrNoRows,
			Cause:          err,
		}
	}
	var existing *Error
	if errors.As(err, &existing) {
		if existing.Operation == "" {
			cp := *existing
			cp.Operation = op
			if cp.Dialect == "" {
				cp.Dialect = dialect
			}
			if cp.RedactedTarget == "" {
				cp.RedactedTarget = redactedTarget
			}
			return &cp
		}
		return err
	}

	out := &Error{
		Kind:           ClassifyKind(err),
		Operation:      op,
		Dialect:        dialect,
		RedactedTarget: redactedTarget,
		Cause:          err,
	}
	var se ServerErrorer
	if errors.As(err, &se) {
		out.SQLState = se.SQLStateCode()
		out.VendorCode = se.VendorErrorCode()
		if se.IsUncertainWireOutcome() {
			out.Uncertain = true
			out.Kind = KindUncertainOutcome
			if strings.Contains(strings.ToLower(op), "commit") {
				out.Sentinel = ErrUncertainCommit
			} else {
				out.Sentinel = ErrUncertainExec
			}
		}
	}
	return out
}

var (
	urlUserInfoPattern = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^/@\s:]+):([^@\s]+)@`)
	dsnUserPassPattern = regexp.MustCompile(`(^|[\s;])([^=\s:@/]+):([^@\s]+)@(tcp|unix)\(`)
	kvSecretPattern    = regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api_key|private_key|passphrase)\s*(=|:)\s*('[^']*'|"[^"]*"|[^\s&;,]+)`)
)

// RedactDSN returns a safe diagnostic representation of a database connection string
// with embedded credentials, passwords, and secret query/key-value parameters replaced
// by "[REDACTED]".
func RedactDSN(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		if u, err := url.Parse(trimmed); err == nil && u.Scheme != "" {
			if u.User != nil {
				user := u.User.Username()
				if _, hasPass := u.User.Password(); hasPass {
					u.User = url.UserPassword(user, "REDACTED")
				}
			}
			q := u.Query()
			changedQ := false
			for k := range q {
				lk := strings.ToLower(k)
				if strings.Contains(lk, "pass") || strings.Contains(lk, "secret") || strings.Contains(lk, "token") || strings.Contains(lk, "key") {
					q.Set(k, "[REDACTED]")
					changedQ = true
				}
			}
			if changedQ {
				u.RawQuery = q.Encode()
			}
			res := u.String()
			res = strings.ReplaceAll(res, ":REDACTED@", ":[REDACTED]@")
			return res
		}
	}
	return SanitizeText(trimmed)
}

// SanitizeText scrubs embedded URL passwords, Go MySQL DSN user:pass@... prefixes,
// and password=/secret=/token= parameters from arbitrary diagnostic strings.
func SanitizeText(s string) string {
	if s == "" {
		return ""
	}
	out := urlUserInfoPattern.ReplaceAllString(s, "${1}${2}:[REDACTED]@")
	out = dsnUserPassPattern.ReplaceAllString(out, "${1}${2}:[REDACTED]@${4}(")
	out = kvSecretPattern.ReplaceAllString(out, "${1}${2}[REDACTED]")
	return out
}
