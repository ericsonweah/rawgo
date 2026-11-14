package rawmongo

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Driver, protocol, transaction, and ORM sentinel errors.
var (
	ErrNoDocuments               = errors.New("rawmongo: no documents in result")
	ErrClientClosed              = errors.New("rawmongo: client is closed")
	ErrAuthenticationFailed      = errors.New("rawmongo: authentication failed")
	ErrServerSelectionTimeout    = errors.New("rawmongo: server selection timeout")
	ErrPoolExhausted             = errors.New("rawmongo: connection pool wait queue timeout")
	ErrIncompatibleServer        = errors.New("rawmongo: server wire version is incompatible")
	ErrDuplicateKeyWrite         = errors.New("rawmongo: E11000 duplicate key error")
	ErrTransactionInvalidState   = errors.New("rawmongo: invalid transaction state transition")
	ErrSessionEnded              = errors.New("rawmongo: session has ended")
	ErrCursorClosed              = errors.New("rawmongo: cursor is closed")
	ErrModelValidation           = errors.New("rawmongo: model validation failed")
	ErrUnsafeQueryOperator       = errors.New("rawmongo: unsafe query operator in scalar filter")
	ErrReplacementHasOperators   = errors.New("rawmongo: replacement document cannot contain $-prefixed keys")
	ErrUpdateNeedsOperators      = errors.New("rawmongo: update document must contain $-prefixed update operators")
	ErrMigrationChecksumMismatch = errors.New("rawmongo: migration checksum mismatch")
	ErrMigrationLockHeld         = errors.New("rawmongo: migration lock is held by another process")
	ErrIndexConflict             = errors.New("rawmongo: existing index conflicts with desired specification")
	ErrInvalidPipeline           = errors.New("rawmongo: invalid aggregation pipeline")
	ErrInvalidRelationship       = errors.New("rawmongo: invalid relationship definition")
	ErrPartialModelWrite         = errors.New("rawmongo: full-document write rejected on partially projected model; use Changeset or UpdateFields")
	ErrPartialProjectionWrite    = ErrPartialModelWrite
	ErrMassAssignmentBlocked     = errors.New("rawmongo: mass assignment blocked for non-fillable or guarded field")
	ErrUnsafeUnrestrictedWrite   = errors.New("rawmongo: unrestricted bulk write or delete requires explicit AllowUnrestricted() or a filter")
	ErrQueryBudgetExceeded       = errors.New("rawmongo: query budget exceeded")
)

// ServerError represents a structured command error returned by a MongoDB server.
type ServerError struct {
	Code     int32
	CodeName string
	Message  string
	Labels   []string
	ErrInfo  Raw
}

func (e *ServerError) Error() string {
	if e.CodeName != "" {
		return fmt.Sprintf("rawmongo: command failed (%s, code %d): %s", e.CodeName, e.Code, e.Message)
	}
	if e.Code != 0 {
		return fmt.Sprintf("rawmongo: command failed (code %d): %s", e.Code, e.Message)
	}
	return fmt.Sprintf("rawmongo: command failed: %s", e.Message)
}

// Unwrap maps duplicate-key server codes (11000, 11001) to ErrDuplicateKeyWrite for errors.Is.
func (e *ServerError) Unwrap() error {
	if e.IsDuplicateKey() {
		return ErrDuplicateKeyWrite
	}
	return nil
}

// HasErrorLabel reports whether e carries the specified MongoDB error label
// (e.g. "TransientTransactionError", "UnknownTransactionCommitResult", "RetryableWriteError").
func (e *ServerError) HasErrorLabel(label string) bool {
	return slices.Contains(e.Labels, label)
}

// IsDuplicateKey reports whether e is a MongoDB duplicate key error (E11000 / E11001).
func (e *ServerError) IsDuplicateKey() bool {
	return e.Code == 11000 || e.Code == 11001 || strings.Contains(e.Message, "E11000")
}

// IsNotWritablePrimary reports whether e indicates a primary stepdown or non-primary target.
func (e *ServerError) IsNotWritablePrimary() bool {
	switch e.Code {
	case 10107, 13435, 13436: // NotWritablePrimary, NotPrimaryNoSecondaryOk, NotPrimaryOrSecondary
		return true
	default:
		return false
	}
}

// IsNodeRecovering reports whether e indicates the server is shutting down or recovering.
func (e *ServerError) IsNodeRecovering() bool {
	switch e.Code {
	case 11600, 11602, 189, 91: // InterruptedAtShutdown, InterruptedDueToReplStateChange, PrimarySteppedDown, ShutdownInProgress
		return true
	default:
		return false
	}
}

// IsRetryableWriteError reports whether e qualifies for a single retryable-write retry per MongoDB spec.
func (e *ServerError) IsRetryableWriteError() bool {
	if e.HasErrorLabel("RetryableWriteError") || e.IsNotWritablePrimary() || e.IsNodeRecovering() {
		return true
	}
	switch e.Code {
	case 6, 7, 89, 9001, 262: // HostUnreachable, HostNotFound, NetworkTimeout, SocketException, ExceededTimeLimit
		return true
	default:
		return false
	}
}

// IsRetryableReadError reports whether e qualifies for a single retryable-read retry per MongoDB spec.
func (e *ServerError) IsRetryableReadError() bool {
	if e.IsNotWritablePrimary() || e.IsNodeRecovering() {
		return true
	}
	switch e.Code {
	case 6, 7, 89, 9001:
		return true
	default:
		return false
	}
}

// IsResumableChangeStreamError reports whether a change stream should automatically resume after e.
func (e *ServerError) IsResumableChangeStreamError() bool {
	if e.HasErrorLabel("ResumableChangeStreamError") || e.IsRetryableReadError() {
		return true
	}
	switch e.Code {
	case 43: // CursorNotFound
		return true
	default:
		return false
	}
}

// WriteError describes a single write failure within an insert, update, delete, or bulkWrite batch.
type WriteError struct {
	Index    int
	Code     int32
	CodeName string
	Message  string
	ErrInfo  Raw
}

func (w WriteError) Error() string {
	return fmt.Sprintf("write error at index %d (code %d): %s", w.Index, w.Code, w.Message)
}

// WriteConcernError describes a writeConcern replication/journaling failure.
type WriteConcernError struct {
	Code     int32
	CodeName string
	Message  string
	ErrInfo  Raw
}

func (w WriteConcernError) Error() string {
	return fmt.Sprintf("write concern error (code %d %s): %s", w.Code, w.CodeName, w.Message)
}

// BulkWriteException aggregates write errors and writeConcern errors from write commands.
type BulkWriteException struct {
	WriteErrors       []WriteError
	WriteConcernError *WriteConcernError
	Labels            []string
}

func (b *BulkWriteException) Error() string {
	var parts []string
	for _, we := range b.WriteErrors {
		parts = append(parts, we.Error())
	}
	if b.WriteConcernError != nil {
		parts = append(parts, b.WriteConcernError.Error())
	}
	return "rawmongo: write exception: " + strings.Join(parts, "; ")
}

// Unwrap maps duplicate-key write errors (11000, 11001) to ErrDuplicateKeyWrite.
func (b *BulkWriteException) Unwrap() error {
	for _, we := range b.WriteErrors {
		if we.Code == 11000 || we.Code == 11001 || strings.Contains(we.Message, "E11000") {
			return ErrDuplicateKeyWrite
		}
	}
	return nil
}

// HasErrorLabel reports whether b carries the specified MongoDB error label.
func (b *BulkWriteException) HasErrorLabel(label string) bool {
	return slices.Contains(b.Labels, label)
}

// AuthError describes an authentication failure without exposing credentials or derived keys.
type AuthError struct {
	Mechanism  AuthMechanism
	AuthSource string
	Username   string
	Reason     string
}

func (a *AuthError) Error() string {
	return fmt.Sprintf("%v (mechanism=%s, authSource=%s, user=%q): %s",
		ErrAuthenticationFailed, a.Mechanism, a.AuthSource, a.Username, a.Reason)
}

func (a *AuthError) Unwrap() error { return ErrAuthenticationFailed }

// parseCommandReplyError inspects a raw BSON command reply for ok:0, writeErrors, or writeConcernError.
func parseCommandReplyError(reply Raw) error {
	if len(reply) < 5 {
		return ErrWireFrameInvalid
	}
	var labels []string
	if lblRV, err := reply.Lookup("errorLabels"); err == nil && lblRV.Type == TypeArray {
		if arr, err := lblRV.Array().Elements(); err == nil {
			for _, el := range arr {
				if s, ok := el.Value().StringValueOK(); ok {
					labels = append(labels, s)
				}
			}
		}
	}

	okVal := 1.0
	if okRV, err := reply.Lookup("ok"); err == nil {
		if f, err := okRV.AsFloat64(); err == nil {
			okVal = f
		}
	}

	if okVal == 0 {
		se := &ServerError{Labels: labels}
		if cRV, err := reply.Lookup("code"); err == nil {
			if c, err := cRV.AsInt64(); err == nil {
				se.Code = int32(c)
			}
		}
		if cnRV, err := reply.Lookup("codeName"); err == nil {
			if s, ok := cnRV.StringValueOK(); ok {
				se.CodeName = s
			}
		}
		if msgRV, err := reply.Lookup("errmsg"); err == nil {
			if s, ok := msgRV.StringValueOK(); ok {
				se.Message = s
			}
		}
		if infoRV, err := reply.Lookup("errInfo"); err == nil && infoRV.Type == TypeEmbeddedDoc {
			se.ErrInfo = infoRV.Document().Clone()
		}
		return se
	}

	// Check for writeErrors and writeConcernError even when ok == 1
	var writeErrs []WriteError
	if weRV, err := reply.Lookup("writeErrors"); err == nil && weRV.Type == TypeArray {
		if elems, err := weRV.Array().Elements(); err == nil {
			for _, el := range elems {
				if el.Value().Type != TypeEmbeddedDoc {
					continue
				}
				doc := el.Value().Document()
				var we WriteError
				if idxRV, err := doc.Lookup("index"); err == nil {
					if v, err := idxRV.AsInt64(); err == nil {
						we.Index = int(v)
					}
				}
				if cRV, err := doc.Lookup("code"); err == nil {
					if v, err := cRV.AsInt64(); err == nil {
						we.Code = int32(v)
					}
				}
				if cnRV, err := doc.Lookup("codeName"); err == nil {
					if s, ok := cnRV.StringValueOK(); ok {
						we.CodeName = s
					}
				}
				if msgRV, err := doc.Lookup("errmsg"); err == nil {
					if s, ok := msgRV.StringValueOK(); ok {
						we.Message = s
					}
				}
				if infoRV, err := doc.Lookup("errInfo"); err == nil && infoRV.Type == TypeEmbeddedDoc {
					we.ErrInfo = infoRV.Document().Clone()
				}
				writeErrs = append(writeErrs, we)
			}
		}
	}

	var wcErr *WriteConcernError
	if wcRV, err := reply.Lookup("writeConcernError"); err == nil && wcRV.Type == TypeEmbeddedDoc {
		doc := wcRV.Document()
		wcErr = &WriteConcernError{}
		if cRV, err := doc.Lookup("code"); err == nil {
			if v, err := cRV.AsInt64(); err == nil {
				wcErr.Code = int32(v)
			}
		}
		if cnRV, err := doc.Lookup("codeName"); err == nil {
			if s, ok := cnRV.StringValueOK(); ok {
				wcErr.CodeName = s
			}
		}
		if msgRV, err := doc.Lookup("errmsg"); err == nil {
			if s, ok := msgRV.StringValueOK(); ok {
				wcErr.Message = s
			}
		}
		if infoRV, err := doc.Lookup("errInfo"); err == nil && infoRV.Type == TypeEmbeddedDoc {
			wcErr.ErrInfo = infoRV.Document().Clone()
		}
	}

	if len(writeErrs) > 0 || wcErr != nil {
		return &BulkWriteException{
			WriteErrors:       writeErrs,
			WriteConcernError: wcErr,
			Labels:            labels,
		}
	}
	return nil
}
