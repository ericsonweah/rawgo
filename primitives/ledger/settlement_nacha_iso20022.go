package ledger

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
)

var (
	// ErrInvalidABARouting indicates an invalid 9-digit ABA routing transit number or failed mod-10 checksum.
	ErrInvalidABARouting = errors.New("ledger: invalid 9-digit ABA routing number")
	// ErrInvalidIBAN indicates an invalid ISO 13616 International Bank Account Number or failed mod-97 check.
	ErrInvalidIBAN = errors.New("ledger: invalid ISO 13616 IBAN")
	// ErrInvalidBIC indicates an invalid ISO 9362 Business Identifier Code (8 or 11 characters).
	ErrInvalidBIC = errors.New("ledger: invalid ISO 9362 BIC")
	// ErrInvalidNACHA indicates a structural, field, or control-total error in a 94-byte NACHA ACH file.
	ErrInvalidNACHA = errors.New("ledger: invalid NACHA ACH file")
	// ErrInvalidISO20022 indicates an invalid ISO 20022 pain.001.001.09 or camt.053.001.08 XML document.
	ErrInvalidISO20022 = errors.New("ledger: invalid ISO 20022 XML message")
	// ErrReconciliationFailed indicates invalid accounts, currency mismatch, or ledger error during 3-way reconciliation.
	ErrReconciliationFailed = errors.New("ledger: settlement reconciliation failed")
)

// GeneralLedger aliases Engine so settlement, reconciliation, and regulatory guardrails operate directly
// on the core double-entry Chart-of-Accounts ledger without adapter wrappers.
type GeneralLedger = Engine

// JournalEntry aliases Transaction for double-entry accounting workflows.
type JournalEntry = Transaction

// NewGeneralLedger constructs a new double-entry GeneralLedger (Engine).
func NewGeneralLedger() *GeneralLedger {
	return NewEngine()
}

// ============================================================================
// 1. ABA Routing, ISO 13616 IBAN & ISO 9362 BIC Validation
// ============================================================================

var abaWeights = [9]int{3, 7, 1, 3, 7, 1, 3, 7, 1}

// ValidateABARoutingNumber verifies that aba9 consists of exactly 9 ASCII digits (not all zero)
// and satisfies the ABA [3,7,1,3,7,1,3,7,1] weighted sum mod 10 == 0 check.
func ValidateABARoutingNumber(aba9 string) error {
	if len(aba9) != 9 {
		return fmt.Errorf("%w: length %d != 9", ErrInvalidABARouting, len(aba9))
	}
	sum := 0
	nonZero := false
	for i := 0; i < 9; i++ {
		c := aba9[i]
		if c < '0' || c > '9' {
			return fmt.Errorf("%w: non-digit at position %d", ErrInvalidABARouting, i)
		}
		d := int(c - '0')
		if d != 0 {
			nonZero = true
		}
		sum += abaWeights[i] * d
	}
	if !nonZero {
		return fmt.Errorf("%w: routing number cannot be all zeros", ErrInvalidABARouting)
	}
	if sum%10 != 0 {
		return fmt.Errorf("%w: checksum mod 10 == %d (expected 0)", ErrInvalidABARouting, sum%10)
	}
	return nil
}

// ComputeABACheckDigit computes the 9th check digit ('0'..'9') for an 8-digit ABA routing prefix.
func ComputeABACheckDigit(routing8 string) (byte, error) {
	if len(routing8) != 8 {
		return 0, fmt.Errorf("%w: expected 8-digit routing prefix, got %d", ErrInvalidABARouting, len(routing8))
	}
	sum := 0
	nonZero := false
	for i := 0; i < 8; i++ {
		c := routing8[i]
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("%w: non-digit in routing prefix", ErrInvalidABARouting)
		}
		d := int(c - '0')
		if d != 0 {
			nonZero = true
		}
		sum += abaWeights[i] * d
	}
	if !nonZero {
		return 0, fmt.Errorf("%w: routing prefix cannot be all zeros", ErrInvalidABARouting)
	}
	chk := (10 - (sum % 10)) % 10
	return byte('0' + chk), nil
}

// ValidateIBAN validates an ISO 13616 IBAN using streaming integer mod-97 arithmetic (mod 97 == 1).
// Optional single ASCII spaces from print formatting are stripped; characters must be uppercase A-Z or 0-9.
func ValidateIBAN(iban string) error {
	var clean [36]byte
	n := 0
	for i := 0; i < len(iban); i++ {
		c := iban[i]
		if c == ' ' {
			continue
		}
		if n >= 34 {
			return fmt.Errorf("%w: length exceeds 34 characters", ErrInvalidIBAN)
		}
		if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z')) {
			return fmt.Errorf("%w: invalid character %q", ErrInvalidIBAN, c)
		}
		clean[n] = c
		n++
	}
	if n < 15 || n > 34 {
		return fmt.Errorf("%w: length %d outside [15, 34]", ErrInvalidIBAN, n)
	}
	if clean[0] < 'A' || clean[0] > 'Z' || clean[1] < 'A' || clean[1] > 'Z' {
		return fmt.Errorf("%w: invalid ISO 3166 country prefix", ErrInvalidIBAN)
	}
	if clean[2] < '0' || clean[2] > '9' || clean[3] < '0' || clean[3] > '9' {
		return fmt.Errorf("%w: check digits must be numeric", ErrInvalidIBAN)
	}
	chkVal := int(clean[2]-'0')*10 + int(clean[3]-'0')
	if chkVal < 2 || chkVal > 98 {
		return fmt.Errorf("%w: check digits %02d outside valid range 02..98", ErrInvalidIBAN, chkVal)
	}

	// Stream rearranged = clean[4:n] + clean[0:4] modulo 97
	rem := 0
	feed := func(c byte) {
		if c >= '0' && c <= '9' {
			rem = (rem*10 + int(c-'0')) % 97
		} else {
			val := int(c-'A') + 10 // 10..35
			rem = (rem*100 + val) % 97
		}
	}
	for i := 4; i < n; i++ {
		feed(clean[i])
	}
	for i := 0; i < 4; i++ {
		feed(clean[i])
	}
	if rem != 1 {
		return fmt.Errorf("%w: mod 97 == %d (expected 1)", ErrInvalidIBAN, rem)
	}
	return nil
}

func normalizeIBANElectronic(iban string) (string, error) {
	if err := ValidateIBAN(iban); err != nil {
		return "", err
	}
	if strings.IndexByte(iban, ' ') < 0 {
		return iban, nil
	}
	return strings.ReplaceAll(iban, " ", ""), nil
}

// ValidateBIC validates an 8- or 11-character ISO 9362 Business Identifier Code:
// 4 uppercase letters (institution), 2 uppercase letters (country), 2 uppercase alphanumeric (location),
// and optional 3 uppercase alphanumeric (branch).
func ValidateBIC(bic string) error {
	if len(bic) != 8 && len(bic) != 11 {
		return fmt.Errorf("%w: length %d must be 8 or 11", ErrInvalidBIC, len(bic))
	}
	for i := 0; i < 6; i++ {
		c := bic[i]
		if c < 'A' || c > 'Z' {
			return fmt.Errorf("%w: position %d must be uppercase A-Z", ErrInvalidBIC, i)
		}
	}
	for i := 6; i < len(bic); i++ {
		c := bic[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return fmt.Errorf("%w: position %d must be uppercase A-Z or 0-9", ErrInvalidBIC, i)
		}
	}
	return nil
}

// ============================================================================
// 2. NACHA ACH 94-Byte Fixed-Width File Generator & Parser
// ============================================================================

const (
	nachaLineLen       = 94
	nachaEntryHashMod  = 10_000_000_000
	nachaMaxEntryMinor = 9_999_999_999
	nachaMaxTotalMinor = 999_999_999_999
)

// NACHA Service Class Codes (Record 5 & 8).
const (
	ACHServiceMixed       = 200
	ACHServiceCreditsOnly = 220
	ACHServiceDebitsOnly  = 225
)

// NACHA Standard Entry Class (SEC) Codes (Record 5).
const (
	ACHSECPPD = "PPD"
	ACHSECCCD = "CCD"
	ACHSECWEB = "WEB"
)

// NACHA Transaction Codes (Record 6).
const (
	ACHCheckingReturnCredit = 21
	ACHCheckingCredit       = 22
	ACHCheckingPrenoteCred  = 23
	ACHCheckingReturnDebit  = 26
	ACHCheckingDebit        = 27
	ACHCheckingPrenoteDeb   = 28
	ACHSavingsReturnCredit  = 31
	ACHSavingsCredit        = 32
	ACHSavingsPrenoteCred   = 33
	ACHSavingsReturnDebit   = 36
	ACHSavingsDebit         = 37
	ACHSavingsPrenoteDeb    = 38
)

// NACHA Addenda Type Codes (Record 7).
const (
	ACHAddendaPaymentInfo = "05"
	ACHAddendaReturnNOC   = "99"
)

// Common NACHA Return Reason Codes (Record 7 Type 99).
const (
	ACHReturnInsufficientFunds      = "R01"
	ACHReturnAccountClosed          = "R02"
	ACHReturnNoAccount              = "R03"
	ACHReturnInvalidAccountNumber   = "R04"
	ACHReturnCustomerNotAuthorized  = "R10"
	ACHReturnCorporateNotAuthorized = "R29"
)

var nachaPaddingLine = strings.Repeat("9", nachaLineLen)

// ACHFileHeader represents NACHA Record Type '1' (File Header Record).
type ACHFileHeader struct {
	PriorityCode             string `json:"priority_code"`              // 2 digits, defaults to "01"
	ImmediateDestination     string `json:"immediate_destination"`      // 9-digit ABA routing number (written as ' ' + 9 digits)
	ImmediateOrigin          string `json:"immediate_origin"`           // 9-digit ABA routing number or 10-char company ID
	FileCreationDate         string `json:"file_creation_date"`         // YYMMDD
	FileCreationTime         string `json:"file_creation_time"`         // HHMM (optional)
	FileIDModifier           string `json:"file_id_modifier"`           // 1 char A-Z / 0-9, defaults to "A"
	ImmediateDestinationName string `json:"immediate_destination_name"` // 23 chars
	ImmediateOriginName      string `json:"immediate_origin_name"`      // 23 chars
	ReferenceCode            string `json:"reference_code,omitempty"`   // 8 chars
}

// ACHBatchHeader represents NACHA Record Type '5' (Company/Batch Header Record).
type ACHBatchHeader struct {
	ServiceClassCode         int    `json:"service_class_code"`                    // 200 mixed, 220 credits, 225 debits
	CompanyName              string `json:"company_name"`                          // 16 chars
	CompanyDiscretionaryData string `json:"company_discretionary_data,omitempty"`  // 20 chars
	CompanyID                string `json:"company_id"`                            // 10 chars
	StandardEntryClassCode   string `json:"standard_entry_class_code"`             // "PPD", "CCD", "WEB"
	CompanyEntryDescription  string `json:"company_entry_description"`             // 10 chars
	CompanyDescriptiveDate   string `json:"company_descriptive_date,omitempty"`    // 6 chars
	EffectiveEntryDate       string `json:"effective_entry_date"`                  // YYMMDD
	SettlementDateJulian     string `json:"settlement_date_julian,omitempty"`      // 3 spaces (operator assigned)
	OriginatorStatusCode     string `json:"originator_status_code,omitempty"`      // 1 char, defaults to "1"
	ODFIRouting              string `json:"odfi_routing"`                          // 8-digit ODFI prefix or 9-digit ABA routing
	BatchNumber              int    `json:"batch_number,omitempty"`                // 1-based batch sequence (7 digits)
}

// ACHAddenda represents NACHA Record Type '7' (type "05" Payment Related Info or type "99" Return/NOC).
type ACHAddenda struct {
	TypeCode            string `json:"type_code"`                       // "05" or "99"
	PaymentInfo         string `json:"payment_info,omitempty"`          // 80 chars for "05", or 44-char AddendaInfo for "99"
	AddendaSequence     int    `json:"addenda_sequence,omitempty"`      // 4 digits for "05"
	EntryDetailSequence string `json:"entry_detail_sequence,omitempty"` // 7 digits for "05"
	ReturnReasonCode    string `json:"return_reason_code,omitempty"`    // "R01", "R02", "R03", "R10", "R29", etc. for "99"
	OriginalTraceNumber string `json:"original_trace_number,omitempty"` // 15 digits for "99"
	DateOfDeath         string `json:"date_of_death,omitempty"`         // 6 chars for "99"
	OriginalRDFIRouting string `json:"original_rdfi_routing,omitempty"` // 8 digits for "99"
	ReturnTraceNumber   string `json:"return_trace_number,omitempty"`   // 15 digits for "99"
}

// ACHEntryDetail represents NACHA Record Type '6' (Entry Detail Record).
type ACHEntryDetail struct {
	TransactionCode   int          `json:"transaction_code"`             // 22, 27, 32, 37 (plus return/prenote codes)
	RDFIRouting       string       `json:"rdfi_routing"`                 // 8-digit RDFI routing (or 9-digit ABA if CheckDigit empty)
	CheckDigit        string       `json:"check_digit,omitempty"`        // 1-digit ABA check digit
	DFIAccountNumber  string       `json:"dfi_account_number"`           // 17 chars
	AmountMinor       int64        `json:"amount_minor"`                 // 10 digits exact minor units (cents)
	IndividualID      string       `json:"individual_id,omitempty"`      // 15 chars
	IndividualName    string       `json:"individual_name"`              // 22 chars
	DiscretionaryData string       `json:"discretionary_data,omitempty"` // 2 chars
	TraceNumber       string       `json:"trace_number,omitempty"`       // 15 digits (auto-assigned from ODFI+seq if empty)
	Addenda           []ACHAddenda `json:"addenda,omitempty"`
}

// ABARouting9 returns the full 9-digit RDFI ABA routing number (8-digit RDFIRouting + 1-digit CheckDigit).
func (e ACHEntryDetail) ABARouting9() string {
	if len(e.RDFIRouting) == 9 && e.CheckDigit == "" {
		return e.RDFIRouting
	}
	return e.RDFIRouting + e.CheckDigit
}

// ACHBatchControl represents NACHA Record Type '8' (Company/Batch Control Record).
type ACHBatchControl struct {
	ServiceClassCode  int    `json:"service_class_code"`
	EntryAddendaCount int    `json:"entry_addenda_count"`
	EntryHash         int64  `json:"entry_hash"`
	TotalDebitMinor   int64  `json:"total_debit_minor"`
	TotalCreditMinor  int64  `json:"total_credit_minor"`
	CompanyID         string `json:"company_id"`
	ODFIRouting       string `json:"odfi_routing"`
	BatchNumber       int    `json:"batch_number"`
}

// ACHFileControl represents NACHA Record Type '9' (File Control Record).
type ACHFileControl struct {
	BatchCount        int   `json:"batch_count"`
	BlockCount        int   `json:"block_count"`
	EntryAddendaCount int   `json:"entry_addenda_count"`
	EntryHash         int64 `json:"entry_hash"`
	TotalDebitMinor   int64 `json:"total_debit_minor"`
	TotalCreditMinor  int64 `json:"total_credit_minor"`
}

// ACHBatch groups a Batch Header (5), Entry Details (6) + Addenda (7), and Batch Control (8).
type ACHBatch struct {
	Header  ACHBatchHeader   `json:"header"`
	Entries []ACHEntryDetail `json:"entries"`
	Control ACHBatchControl  `json:"control"`
}

// ACHFile represents a complete 94-byte fixed-width NACHA ACH file.
type ACHFile struct {
	Header  ACHFileHeader  `json:"header"`
	Batches []ACHBatch     `json:"batches"`
	Control ACHFileControl `json:"control"`
}

func classifyACHTransactionCode(code int) (isCredit bool, isDebit bool, ok bool) {
	switch code {
	case ACHCheckingReturnCredit, ACHCheckingCredit, ACHCheckingPrenoteCred,
		ACHSavingsReturnCredit, ACHSavingsCredit, ACHSavingsPrenoteCred:
		return true, false, true
	case ACHCheckingReturnDebit, ACHCheckingDebit, ACHCheckingPrenoteDeb,
		ACHSavingsReturnDebit, ACHSavingsDebit, ACHSavingsPrenoteDeb:
		return false, true, true
	default:
		return false, false, false
	}
}

func isValidSECCode(sec string) bool {
	switch sec {
	case ACHSECPPD, ACHSECCCD, ACHSECWEB, "TEL", "CIE", "CTX", "IAT":
		return true
	default:
		return false
	}
}

func isValidReturnReasonCode(code string) bool {
	if len(code) != 3 {
		return false
	}
	if code[0] != 'R' && code[0] != 'C' {
		return false
	}
	return code[1] >= '0' && code[1] <= '9' && code[2] >= '0' && code[2] <= '9'
}

func checkASCIIPrintable(s string, fieldName string) error {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b > 0x7E {
			return fmt.Errorf("%w: non-printable/non-ASCII byte 0x%02x in %s", ErrInvalidNACHA, b, fieldName)
		}
	}
	return nil
}

func checkAllDigits(s string, expectedLen int, fieldName string) error {
	if len(s) != expectedLen {
		return fmt.Errorf("%w: %s length %d != %d", ErrInvalidNACHA, fieldName, len(s), expectedLen)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return fmt.Errorf("%w: %s contains non-digit at %d", ErrInvalidNACHA, fieldName, i)
		}
	}
	return nil
}

// writeAlpha writes left-justified, space-padded ASCII bytes into dst.
func writeAlpha(dst []byte, s string, fieldName string) error {
	if err := checkASCIIPrintable(s, fieldName); err != nil {
		return err
	}
	for i := range dst {
		if i < len(s) {
			dst[i] = s[i]
		} else {
			dst[i] = ' '
		}
	}
	return nil
}

// writeUintZeroPad writes v right-justified, zero-padded into dst.
func writeUintZeroPad(dst []byte, v int64, fieldName string) error {
	if v < 0 {
		return fmt.Errorf("%w: negative numeric field %s=%d", ErrInvalidNACHA, fieldName, v)
	}
	rem := v
	for i := len(dst) - 1; i >= 0; i-- {
		dst[i] = byte('0' + (rem % 10))
		rem /= 10
	}
	if rem > 0 {
		return fmt.Errorf("%w: numeric field %s=%d overflows %d digits", ErrInvalidNACHA, fieldName, v, len(dst))
	}
	return nil
}

func parseFixedDigitsInt64(s string, fieldName string) (int64, error) {
	var v int64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("%w: non-digit in %s (%q)", ErrInvalidNACHA, fieldName, s)
		}
		v = v*10 + int64(c-'0')
	}
	return v, nil
}

func resolveODFI8(odfi string) (string, error) {
	s := strings.TrimSpace(odfi)
	switch len(s) {
	case 9:
		if err := ValidateABARoutingNumber(s); err != nil {
			return "", err
		}
		return s[:8], nil
	case 8:
		if _, err := ComputeABACheckDigit(s); err != nil {
			return "", err
		}
		return s, nil
	default:
		return "", fmt.Errorf("%w: ODFI routing %q must be 8 or 9 digits", ErrInvalidABARouting, odfi)
	}
}

func resolveEntryRDFI(rdfi, checkDigit string) (rdfi8 string, chk byte, rdfiVal int64, err error) {
	r := strings.TrimSpace(rdfi)
	c := strings.TrimSpace(checkDigit)
	var aba9 string
	switch {
	case len(r) == 9 && c == "":
		aba9 = r
	case len(r) == 8 && len(c) == 1:
		aba9 = r + c
	case len(r) == 9 && len(c) == 1 && r[8] == c[0]:
		aba9 = r
	default:
		return "", 0, 0, fmt.Errorf("%w: RDFI routing %q + check digit %q must form 9 digits", ErrInvalidABARouting, rdfi, checkDigit)
	}
	if err := ValidateABARoutingNumber(aba9); err != nil {
		return "", 0, 0, err
	}
	val, _ := parseFixedDigitsInt64(aba9[:8], "rdfi_routing")
	return aba9[:8], aba9[8], val, nil
}

func formatImmediateRouting10(raw string, requireABA bool, fieldName string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if requireABA || len(trimmed) == 9 {
		if err := ValidateABARoutingNumber(trimmed); err != nil {
			return "", fmt.Errorf("%s: %w", fieldName, err)
		}
		return " " + trimmed, nil
	}
	if len(raw) == 10 && raw[0] == ' ' {
		if err := ValidateABARoutingNumber(raw[1:]); err != nil {
			return "", fmt.Errorf("%s: %w", fieldName, err)
		}
		return raw, nil
	}
	if len(trimmed) == 10 {
		if err := checkAllDigits(trimmed, 10, fieldName); err != nil {
			return "", err
		}
		return trimmed, nil
	}
	return "", fmt.Errorf("%w: %s %q must be a 9-digit ABA routing number (or 10-digit company origin ID)", ErrInvalidABARouting, fieldName, raw)
}

// EncodeNACHA validates all ABA routing numbers, SEC/ServiceClass/Transaction codes, computes exact
// minor-unit debit/credit control totals and modulo-10^10 EntryHash checksums, pads trailing lines to
// a multiple of 10 with 94 '9' bytes, and guarantees every emitted line is strictly 94 ASCII bytes.
func EncodeNACHA(file *ACHFile) (string, error) {
	if file == nil {
		return "", fmt.Errorf("%w: nil ACHFile", ErrInvalidNACHA)
	}
	if len(file.Batches) == 0 {
		return "", fmt.Errorf("%w: file must contain at least one batch", ErrInvalidNACHA)
	}

	// Estimate unpadded line count for single-allocation strings.Builder sizing
	unpaddedLines := 2 // File Header (1) + File Control (9)
	for i := range file.Batches {
		if len(file.Batches[i].Entries) == 0 {
			return "", fmt.Errorf("%w: batch %d contains zero entries", ErrInvalidNACHA, i+1)
		}
		unpaddedLines += 2 + len(file.Batches[i].Entries)
		for j := range file.Batches[i].Entries {
			unpaddedLines += len(file.Batches[i].Entries[j].Addenda)
		}
	}
	blockCount := (unpaddedLines + 9) / 10
	padLines := blockCount*10 - unpaddedLines
	totalLines := unpaddedLines + padLines

	var sb strings.Builder
	sb.Grow(totalLines*95 - 1)

	var buf [nachaLineLen]byte
	lineIdx := 0
	emitBuf := func() {
		if lineIdx > 0 {
			sb.WriteByte('\n')
		}
		sb.Write(buf[:])
		lineIdx++
	}

	// ---- Record 1: File Header ----
	prio := file.Header.PriorityCode
	if prio == "" {
		prio = "01"
	}
	if err := checkAllDigits(prio, 2, "priority_code"); err != nil {
		return "", err
	}
	immDest10, err := formatImmediateRouting10(file.Header.ImmediateDestination, true, "immediate_destination")
	if err != nil {
		return "", err
	}
	immOrig10, err := formatImmediateRouting10(file.Header.ImmediateOrigin, false, "immediate_origin")
	if err != nil {
		return "", err
	}
	creationDate := file.Header.FileCreationDate
	if creationDate == "" {
		creationDate = "260101"
	}
	if err := checkAllDigits(creationDate, 6, "file_creation_date"); err != nil {
		return "", err
	}
	creationTime := file.Header.FileCreationTime
	if creationTime == "" {
		creationTime = "0000"
	}
	if creationTime != "    " {
		if err := checkAllDigits(creationTime, 4, "file_creation_time"); err != nil {
			return "", err
		}
	}
	mod := file.Header.FileIDModifier
	if mod == "" {
		mod = "A"
	}
	if len(mod) != 1 || !((mod[0] >= 'A' && mod[0] <= 'Z') || (mod[0] >= '0' && mod[0] <= '9')) {
		return "", fmt.Errorf("%w: invalid file_id_modifier %q", ErrInvalidNACHA, mod)
	}

	buf[0] = '1'
	copy(buf[1:3], prio)
	copy(buf[3:13], immDest10)
	copy(buf[13:23], immOrig10)
	copy(buf[23:29], creationDate)
	copy(buf[29:33], creationTime)
	buf[33] = mod[0]
	copy(buf[34:37], "094")
	copy(buf[37:39], "10")
	buf[39] = '1'
	if err := writeAlpha(buf[40:63], file.Header.ImmediateDestinationName, "immediate_destination_name"); err != nil {
		return "", err
	}
	if err := writeAlpha(buf[63:86], file.Header.ImmediateOriginName, "immediate_origin_name"); err != nil {
		return "", err
	}
	if err := writeAlpha(buf[86:94], file.Header.ReferenceCode, "reference_code"); err != nil {
		return "", err
	}
	emitBuf()

	// ---- Batches: Record 5, Record 6, Record 7, Record 8 ----
	var fileEntryAddendaCount int
	var fileEntryHashSum int64
	var fileDebitMinor int64
	var fileCreditMinor int64
	globalTraceSeq := 0

	for bIdx := range file.Batches {
		batch := &file.Batches[bIdx]
		scc := batch.Header.ServiceClassCode
		if scc == 0 {
			scc = ACHServiceMixed
		}
		if scc != ACHServiceMixed && scc != ACHServiceCreditsOnly && scc != ACHServiceDebitsOnly {
			return "", fmt.Errorf("%w: unsupported service_class_code %d in batch %d", ErrInvalidNACHA, scc, bIdx+1)
		}
		sec := strings.ToUpper(strings.TrimSpace(batch.Header.StandardEntryClassCode))
		if !isValidSECCode(sec) {
			return "", fmt.Errorf("%w: unsupported SEC code %q in batch %d", ErrInvalidNACHA, batch.Header.StandardEntryClassCode, bIdx+1)
		}
		odfi8, err := resolveODFI8(batch.Header.ODFIRouting)
		if err != nil {
			return "", fmt.Errorf("batch %d: %w", bIdx+1, err)
		}
		effDate := batch.Header.EffectiveEntryDate
		if effDate == "" {
			effDate = creationDate
		}
		if err := checkAllDigits(effDate, 6, "effective_entry_date"); err != nil {
			return "", err
		}
		origStatus := batch.Header.OriginatorStatusCode
		if origStatus == "" {
			origStatus = "1"
		}
		if len(origStatus) != 1 || origStatus[0] < '0' || origStatus[0] > '9' {
			return "", fmt.Errorf("%w: invalid originator_status_code %q", ErrInvalidNACHA, origStatus)
		}
		batchNum := batch.Header.BatchNumber
		if batchNum <= 0 {
			batchNum = bIdx + 1
		}
		entryDesc := batch.Header.CompanyEntryDescription
		if strings.TrimSpace(entryDesc) == "" {
			entryDesc = "SETTLEMENT"
		}
		settleJulian := batch.Header.SettlementDateJulian
		if settleJulian == "" {
			settleJulian = "   "
		}
		if len(settleJulian) > 3 {
			return "", fmt.Errorf("%w: settlement_date_julian exceeds 3 chars", ErrInvalidNACHA)
		}

		// Emit Record 5
		buf[0] = '5'
		if err := writeUintZeroPad(buf[1:4], int64(scc), "service_class_code"); err != nil {
			return "", err
		}
		if err := writeAlpha(buf[4:20], batch.Header.CompanyName, "company_name"); err != nil {
			return "", err
		}
		if err := writeAlpha(buf[20:40], batch.Header.CompanyDiscretionaryData, "company_discretionary_data"); err != nil {
			return "", err
		}
		if err := writeAlpha(buf[40:50], batch.Header.CompanyID, "company_id"); err != nil {
			return "", err
		}
		copy(buf[50:53], sec)
		if err := writeAlpha(buf[53:63], entryDesc, "company_entry_description"); err != nil {
			return "", err
		}
		if err := writeAlpha(buf[63:69], batch.Header.CompanyDescriptiveDate, "company_descriptive_date"); err != nil {
			return "", err
		}
		copy(buf[69:75], effDate)
		if err := writeAlpha(buf[75:78], settleJulian, "settlement_date_julian"); err != nil {
			return "", err
		}
		buf[78] = origStatus[0]
		copy(buf[79:87], odfi8)
		if err := writeUintZeroPad(buf[87:94], int64(batchNum), "batch_number"); err != nil {
			return "", err
		}
		emitBuf()

		var batchEntryAddendaCount int
		var batchHashSum int64
		var batchDebitMinor int64
		var batchCreditMinor int64

		for eIdx := range batch.Entries {
			entry := &batch.Entries[eIdx]
			isCredit, isDebit, ok := classifyACHTransactionCode(entry.TransactionCode)
			if !ok {
				return "", fmt.Errorf("%w: invalid transaction_code %d in batch %d entry %d", ErrInvalidNACHA, entry.TransactionCode, bIdx+1, eIdx+1)
			}
			if scc == ACHServiceCreditsOnly && isDebit {
				return "", fmt.Errorf("%w: debit entry in credits-only (220) batch %d", ErrInvalidNACHA, bIdx+1)
			}
			if scc == ACHServiceDebitsOnly && isCredit {
				return "", fmt.Errorf("%w: credit entry in debits-only (225) batch %d", ErrInvalidNACHA, bIdx+1)
			}
			if entry.AmountMinor < 0 || entry.AmountMinor > nachaMaxEntryMinor {
				return "", fmt.Errorf("%w: entry amount_minor %d out of range [0, %d]", ErrInvalidNACHA, entry.AmountMinor, nachaMaxEntryMinor)
			}

			rdfi8, chkByte, rdfiVal, err := resolveEntryRDFI(entry.RDFIRouting, entry.CheckDigit)
			if err != nil {
				return "", fmt.Errorf("batch %d entry %d: %w", bIdx+1, eIdx+1, err)
			}
			if strings.TrimSpace(entry.DFIAccountNumber) == "" {
				return "", fmt.Errorf("%w: empty dfi_account_number in batch %d entry %d", ErrInvalidNACHA, bIdx+1, eIdx+1)
			}

			globalTraceSeq++
			trace := entry.TraceNumber
			if trace == "" {
				var tBuf [15]byte
				copy(tBuf[0:8], odfi8)
				if err := writeUintZeroPad(tBuf[8:15], int64(globalTraceSeq), "trace_seq"); err != nil {
					return "", err
				}
				trace = string(tBuf[:])
				entry.TraceNumber = trace
			} else if err := checkAllDigits(trace, 15, "trace_number"); err != nil {
				return "", err
			}

			addInd := byte('0')
			if len(entry.Addenda) > 0 {
				addInd = '1'
			}

			// Emit Record 6
			buf[0] = '6'
			if err := writeUintZeroPad(buf[1:3], int64(entry.TransactionCode), "transaction_code"); err != nil {
				return "", err
			}
			copy(buf[3:11], rdfi8)
			buf[11] = chkByte
			if err := writeAlpha(buf[12:29], entry.DFIAccountNumber, "dfi_account_number"); err != nil {
				return "", err
			}
			if err := writeUintZeroPad(buf[29:39], entry.AmountMinor, "amount_minor"); err != nil {
				return "", err
			}
			if err := writeAlpha(buf[39:54], entry.IndividualID, "individual_id"); err != nil {
				return "", err
			}
			if err := writeAlpha(buf[54:76], entry.IndividualName, "individual_name"); err != nil {
				return "", err
			}
			if err := writeAlpha(buf[76:78], entry.DiscretionaryData, "discretionary_data"); err != nil {
				return "", err
			}
			buf[78] = addInd
			copy(buf[79:94], trace)
			emitBuf()

			batchEntryAddendaCount++
			batchHashSum = (batchHashSum + rdfiVal) % nachaEntryHashMod
			if isDebit {
				next, ok := safeAddInt64(batchDebitMinor, entry.AmountMinor)
				if !ok || next > nachaMaxTotalMinor {
					return "", fmt.Errorf("%w: batch debit total overflow", ErrInvalidNACHA)
				}
				batchDebitMinor = next
			} else if isCredit {
				next, ok := safeAddInt64(batchCreditMinor, entry.AmountMinor)
				if !ok || next > nachaMaxTotalMinor {
					return "", fmt.Errorf("%w: batch credit total overflow", ErrInvalidNACHA)
				}
				batchCreditMinor = next
			}

			// Emit Record 7 Addenda (if any)
			for aIdx := range entry.Addenda {
				add := &entry.Addenda[aIdx]
				switch add.TypeCode {
				case ACHAddendaPaymentInfo:
					seq := add.AddendaSequence
					if seq <= 0 {
						seq = aIdx + 1
					}
					edSeq := add.EntryDetailSequence
					if edSeq == "" {
						edSeq = trace[8:15]
					} else if err := checkAllDigits(edSeq, 7, "entry_detail_sequence"); err != nil {
						return "", err
					}
					buf[0] = '7'
					copy(buf[1:3], ACHAddendaPaymentInfo)
					if err := writeAlpha(buf[3:83], add.PaymentInfo, "payment_info"); err != nil {
						return "", err
					}
					if err := writeUintZeroPad(buf[83:87], int64(seq), "addenda_sequence"); err != nil {
						return "", err
					}
					copy(buf[87:94], edSeq)
					emitBuf()

				case ACHAddendaReturnNOC:
					if !isValidReturnReasonCode(add.ReturnReasonCode) {
						return "", fmt.Errorf("%w: invalid return_reason_code %q", ErrInvalidNACHA, add.ReturnReasonCode)
					}
					if err := checkAllDigits(add.OriginalTraceNumber, 15, "original_trace_number"); err != nil {
						return "", err
					}
					origRDFI8 := add.OriginalRDFIRouting
					if origRDFI8 == "" {
						origRDFI8 = add.OriginalTraceNumber[0:8]
					}
					if err := checkAllDigits(origRDFI8, 8, "original_rdfi_routing"); err != nil {
						return "", err
					}
					retTrace := add.ReturnTraceNumber
					if retTrace == "" {
						retTrace = trace
					}
					if err := checkAllDigits(retTrace, 15, "return_trace_number"); err != nil {
						return "", err
					}
					buf[0] = '7'
					copy(buf[1:3], ACHAddendaReturnNOC)
					copy(buf[3:6], add.ReturnReasonCode)
					copy(buf[6:21], add.OriginalTraceNumber)
					if err := writeAlpha(buf[21:27], add.DateOfDeath, "date_of_death"); err != nil {
						return "", err
					}
					copy(buf[27:35], origRDFI8)
					if err := writeAlpha(buf[35:79], add.PaymentInfo, "return_addenda_info"); err != nil {
						return "", err
					}
					copy(buf[79:94], retTrace)
					emitBuf()

				default:
					return "", fmt.Errorf("%w: unsupported addenda type_code %q", ErrInvalidNACHA, add.TypeCode)
				}
				batchEntryAddendaCount++
			}
		}

		batch.Control = ACHBatchControl{
			ServiceClassCode:  scc,
			EntryAddendaCount: batchEntryAddendaCount,
			EntryHash:         batchHashSum,
			TotalDebitMinor:   batchDebitMinor,
			TotalCreditMinor:  batchCreditMinor,
			CompanyID:         batch.Header.CompanyID,
			ODFIRouting:       odfi8,
			BatchNumber:       batchNum,
		}

		// Emit Record 8: Batch Control
		buf[0] = '8'
		if err := writeUintZeroPad(buf[1:4], int64(scc), "batch_control.service_class_code"); err != nil {
			return "", err
		}
		if err := writeUintZeroPad(buf[4:10], int64(batchEntryAddendaCount), "batch_control.entry_addenda_count"); err != nil {
			return "", err
		}
		if err := writeUintZeroPad(buf[10:20], batchHashSum, "batch_control.entry_hash"); err != nil {
			return "", err
		}
		if err := writeUintZeroPad(buf[20:32], batchDebitMinor, "batch_control.total_debit_minor"); err != nil {
			return "", err
		}
		if err := writeUintZeroPad(buf[32:44], batchCreditMinor, "batch_control.total_credit_minor"); err != nil {
			return "", err
		}
		if err := writeAlpha(buf[44:54], batch.Header.CompanyID, "batch_control.company_id"); err != nil {
			return "", err
		}
		_ = writeAlpha(buf[54:73], "", "mac")
		_ = writeAlpha(buf[73:79], "", "reserved")
		copy(buf[79:87], odfi8)
		if err := writeUintZeroPad(buf[87:94], int64(batchNum), "batch_control.batch_number"); err != nil {
			return "", err
		}
		emitBuf()

		fileEntryAddendaCount += batchEntryAddendaCount
		fileEntryHashSum = (fileEntryHashSum + batchHashSum) % nachaEntryHashMod
		nextFileDeb, ok1 := safeAddInt64(fileDebitMinor, batchDebitMinor)
		nextFileCred, ok2 := safeAddInt64(fileCreditMinor, batchCreditMinor)
		if !ok1 || !ok2 || nextFileDeb > nachaMaxTotalMinor || nextFileCred > nachaMaxTotalMinor {
			return "", fmt.Errorf("%w: file debit/credit total overflow", ErrInvalidNACHA)
		}
		fileDebitMinor = nextFileDeb
		fileCreditMinor = nextFileCred
	}

	file.Control = ACHFileControl{
		BatchCount:        len(file.Batches),
		BlockCount:        blockCount,
		EntryAddendaCount: fileEntryAddendaCount,
		EntryHash:         fileEntryHashSum,
		TotalDebitMinor:   fileDebitMinor,
		TotalCreditMinor:  fileCreditMinor,
	}

	// ---- Record 9: File Control ----
	buf[0] = '9'
	if err := writeUintZeroPad(buf[1:7], int64(file.Control.BatchCount), "file_control.batch_count"); err != nil {
		return "", err
	}
	if err := writeUintZeroPad(buf[7:13], int64(file.Control.BlockCount), "file_control.block_count"); err != nil {
		return "", err
	}
	if err := writeUintZeroPad(buf[13:21], int64(file.Control.EntryAddendaCount), "file_control.entry_addenda_count"); err != nil {
		return "", err
	}
	if err := writeUintZeroPad(buf[21:31], file.Control.EntryHash, "file_control.entry_hash"); err != nil {
		return "", err
	}
	if err := writeUintZeroPad(buf[31:43], file.Control.TotalDebitMinor, "file_control.total_debit_minor"); err != nil {
		return "", err
	}
	if err := writeUintZeroPad(buf[43:55], file.Control.TotalCreditMinor, "file_control.total_credit_minor"); err != nil {
		return "", err
	}
	_ = writeAlpha(buf[55:94], "", "file_control.reserved")
	emitBuf()

	// ---- Blocking Pad Lines (94 '9's to reach multiple of 10 lines) ----
	for p := 0; p < padLines; p++ {
		sb.WriteByte('\n')
		sb.WriteString(nachaPaddingLine)
		lineIdx++
	}

	return sb.String(), nil
}

// ParseNACHA parses a 94-byte fixed-width NACHA ACH file, strips trailing '999...' blocking lines,
// and strictly validates all ABA routing numbers, addenda indicators, batch control records, and file control totals.
func ParseNACHA(raw string) (*ACHFile, error) {
	if raw == "" {
		return nil, fmt.Errorf("%w: empty input", ErrInvalidNACHA)
	}
	// Strip single trailing newline if present
	if strings.HasSuffix(raw, "\r\n") {
		raw = raw[:len(raw)-2]
	} else if strings.HasSuffix(raw, "\n") {
		raw = raw[:len(raw)-1]
	}

	var lines []string
	start := 0
	for i := 0; i <= len(raw); i++ {
		if i == len(raw) || raw[i] == '\n' {
			line := raw[start:i]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			lineNum := len(lines) + 1
			if len(line) != nachaLineLen {
				return nil, fmt.Errorf("%w: line %d has %d bytes, expected 94", ErrInvalidNACHA, lineNum, len(line))
			}
			if err := checkASCIIPrintable(line, fmt.Sprintf("line %d", lineNum)); err != nil {
				return nil, err
			}
			lines = append(lines, line)
			start = i + 1
		}
	}

	totalLinesWithPad := len(lines)
	// Strip trailing 94-'9' blocking pad lines
	for len(lines) > 0 && lines[len(lines)-1] == nachaPaddingLine {
		lines = lines[:len(lines)-1]
	}
	if len(lines) < 4 {
		return nil, fmt.Errorf("%w: insufficient unpadded records (%d)", ErrInvalidNACHA, len(lines))
	}
	if lines[0][0] != '1' {
		return nil, fmt.Errorf("%w: first record must be File Header '1', got %q", ErrInvalidNACHA, lines[0][0])
	}
	if lines[len(lines)-1][0] != '9' {
		return nil, fmt.Errorf("%w: last unpadded record must be File Control '9', got %q", ErrInvalidNACHA, lines[len(lines)-1][0])
	}

	// Parse Record 1: File Header
	hLine := lines[0]
	if hLine[34:37] != "094" || hLine[37:39] != "10" || hLine[39] != '1' {
		return nil, fmt.Errorf("%w: invalid Record 1 size/blocking/format (%q/%q/%c)", ErrInvalidNACHA, hLine[34:37], hLine[37:39], hLine[39])
	}
	immDest := strings.TrimSpace(hLine[3:13])
	if err := ValidateABARoutingNumber(immDest); err != nil {
		return nil, fmt.Errorf("%w: Record 1 immediate_destination: %v", ErrInvalidNACHA, err)
	}
	immOrig := strings.TrimSpace(hLine[13:23])
	if len(immOrig) == 9 {
		if err := ValidateABARoutingNumber(immOrig); err != nil {
			return nil, fmt.Errorf("%w: Record 1 immediate_origin: %v", ErrInvalidNACHA, err)
		}
	} else if err := checkAllDigits(immOrig, 10, "immediate_origin"); err != nil {
		return nil, err
	}

	out := &ACHFile{
		Header: ACHFileHeader{
			PriorityCode:             hLine[1:3],
			ImmediateDestination:     immDest,
			ImmediateOrigin:          immOrig,
			FileCreationDate:         hLine[23:29],
			FileCreationTime:         strings.TrimRight(hLine[29:33], " "),
			FileIDModifier:           hLine[33:34],
			ImmediateDestinationName: strings.TrimRight(hLine[40:63], " "),
			ImmediateOriginName:      strings.TrimRight(hLine[63:86], " "),
			ReferenceCode:            strings.TrimRight(hLine[86:94], " "),
		},
	}

	var fileEntryAddenda int
	var fileEntryHash int64
	var fileDebitMinor int64
	var fileCreditMinor int64

	idx := 1
	endIdx := len(lines) - 1
	for idx < endIdx {
		bLine := lines[idx]
		if bLine[0] != '5' {
			return nil, fmt.Errorf("%w: expected Batch Header '5' at line %d, got %q", ErrInvalidNACHA, idx+1, bLine[0])
		}
		scc64, err := parseFixedDigitsInt64(bLine[1:4], "batch_header.service_class_code")
		if err != nil {
			return nil, err
		}
		scc := int(scc64)
		if scc != ACHServiceMixed && scc != ACHServiceCreditsOnly && scc != ACHServiceDebitsOnly {
			return nil, fmt.Errorf("%w: unsupported service_class_code %d at line %d", ErrInvalidNACHA, scc, idx+1)
		}
		sec := bLine[50:53]
		if !isValidSECCode(sec) {
			return nil, fmt.Errorf("%w: invalid SEC code %q at line %d", ErrInvalidNACHA, sec, idx+1)
		}
		odfi8 := bLine[79:87]
		if _, err := ComputeABACheckDigit(odfi8); err != nil {
			return nil, fmt.Errorf("%w: batch header odfi_routing at line %d: %v", ErrInvalidNACHA, idx+1, err)
		}
		bNum64, err := parseFixedDigitsInt64(bLine[87:94], "batch_header.batch_number")
		if err != nil {
			return nil, err
		}

		batch := ACHBatch{
			Header: ACHBatchHeader{
				ServiceClassCode:         scc,
				CompanyName:              strings.TrimRight(bLine[4:20], " "),
				CompanyDiscretionaryData: strings.TrimRight(bLine[20:40], " "),
				CompanyID:                strings.TrimRight(bLine[40:50], " "),
				StandardEntryClassCode:   sec,
				CompanyEntryDescription:  strings.TrimRight(bLine[53:63], " "),
				CompanyDescriptiveDate:   strings.TrimRight(bLine[63:69], " "),
				EffectiveEntryDate:       bLine[69:75],
				SettlementDateJulian:     strings.TrimRight(bLine[75:78], " "),
				OriginatorStatusCode:     bLine[78:79],
				ODFIRouting:              odfi8,
				BatchNumber:              int(bNum64),
			},
		}
		idx++

		var calcEntryAddenda int
		var calcHash int64
		var calcDebit int64
		var calcCredit int64

		for idx < endIdx && lines[idx][0] == '6' {
			eLine := lines[idx]
			tc64, err := parseFixedDigitsInt64(eLine[1:3], "entry.transaction_code")
			if err != nil {
				return nil, err
			}
			isCred, isDeb, ok := classifyACHTransactionCode(int(tc64))
			if !ok {
				return nil, fmt.Errorf("%w: unsupported transaction_code %d at line %d", ErrInvalidNACHA, tc64, idx+1)
			}
			if scc == ACHServiceCreditsOnly && isDeb {
				return nil, fmt.Errorf("%w: debit entry inside credits-only (220) batch at line %d", ErrInvalidNACHA, idx+1)
			}
			if scc == ACHServiceDebitsOnly && isCred {
				return nil, fmt.Errorf("%w: credit entry inside debits-only (225) batch at line %d", ErrInvalidNACHA, idx+1)
			}

			rdfi8, chkByte, rdfiVal, err := resolveEntryRDFI(eLine[3:11], eLine[11:12])
			if err != nil {
				return nil, fmt.Errorf("%w: line %d RDFI routing: %v", ErrInvalidNACHA, idx+1, err)
			}
			amtMinor, err := parseFixedDigitsInt64(eLine[29:39], "entry.amount_minor")
			if err != nil {
				return nil, err
			}
			addInd := eLine[78]
			if addInd != '0' && addInd != '1' {
				return nil, fmt.Errorf("%w: invalid addenda indicator %q at line %d", ErrInvalidNACHA, addInd, idx+1)
			}
			trace := eLine[79:94]
			if err := checkAllDigits(trace, 15, "entry.trace_number"); err != nil {
				return nil, err
			}

			entry := ACHEntryDetail{
				TransactionCode:   int(tc64),
				RDFIRouting:       rdfi8,
				CheckDigit:        string(chkByte),
				DFIAccountNumber:  strings.TrimRight(eLine[12:29], " "),
				AmountMinor:       amtMinor,
				IndividualID:      strings.TrimRight(eLine[39:54], " "),
				IndividualName:    strings.TrimRight(eLine[54:76], " "),
				DiscretionaryData: strings.TrimRight(eLine[76:78], " "),
				TraceNumber:       trace,
			}
			idx++
			calcEntryAddenda++
			calcHash = (calcHash + rdfiVal) % nachaEntryHashMod
			if isDeb {
				calcDebit += amtMinor
			} else if isCred {
				calcCredit += amtMinor
			}

			for idx < endIdx && lines[idx][0] == '7' {
				aLine := lines[idx]
				typeCode := aLine[1:3]
				switch typeCode {
				case ACHAddendaPaymentInfo:
					seq64, err := parseFixedDigitsInt64(aLine[83:87], "addenda.sequence")
					if err != nil {
						return nil, err
					}
					if err := checkAllDigits(aLine[87:94], 7, "addenda.entry_detail_sequence"); err != nil {
						return nil, err
					}
					entry.Addenda = append(entry.Addenda, ACHAddenda{
						TypeCode:            ACHAddendaPaymentInfo,
						PaymentInfo:         strings.TrimRight(aLine[3:83], " "),
						AddendaSequence:     int(seq64),
						EntryDetailSequence: aLine[87:94],
					})
				case ACHAddendaReturnNOC:
					reason := aLine[3:6]
					if !isValidReturnReasonCode(reason) {
						return nil, fmt.Errorf("%w: invalid return_reason_code %q at line %d", ErrInvalidNACHA, reason, idx+1)
					}
					origTrace := aLine[6:21]
					if err := checkAllDigits(origTrace, 15, "addenda99.original_trace_number"); err != nil {
						return nil, err
					}
					origRDFI8 := aLine[27:35]
					if err := checkAllDigits(origRDFI8, 8, "addenda99.original_rdfi_routing"); err != nil {
						return nil, err
					}
					retTrace := aLine[79:94]
					if err := checkAllDigits(retTrace, 15, "addenda99.return_trace_number"); err != nil {
						return nil, err
					}
					entry.Addenda = append(entry.Addenda, ACHAddenda{
						TypeCode:            ACHAddendaReturnNOC,
						ReturnReasonCode:    reason,
						OriginalTraceNumber: origTrace,
						DateOfDeath:         strings.TrimRight(aLine[21:27], " "),
						OriginalRDFIRouting: origRDFI8,
						PaymentInfo:         strings.TrimRight(aLine[35:79], " "),
						ReturnTraceNumber:   retTrace,
					})
				default:
					return nil, fmt.Errorf("%w: unsupported addenda type_code %q at line %d", ErrInvalidNACHA, typeCode, idx+1)
				}
				idx++
				calcEntryAddenda++
			}

			if addInd == '0' && len(entry.Addenda) > 0 {
				return nil, fmt.Errorf("%w: entry trace %s had addenda_indicator='0' but %d addenda records followed", ErrInvalidNACHA, trace, len(entry.Addenda))
			}
			if addInd == '1' && len(entry.Addenda) == 0 {
				return nil, fmt.Errorf("%w: entry trace %s had addenda_indicator='1' but 0 addenda records followed", ErrInvalidNACHA, trace)
			}

			batch.Entries = append(batch.Entries, entry)
		}

		if len(batch.Entries) == 0 {
			return nil, fmt.Errorf("%w: batch %d contains zero entries", ErrInvalidNACHA, batch.Header.BatchNumber)
		}
		if idx >= endIdx || lines[idx][0] != '8' {
			return nil, fmt.Errorf("%w: expected Batch Control '8' at line %d", ErrInvalidNACHA, idx+1)
		}

		// Parse and verify Record 8: Batch Control
		cLine := lines[idx]
		cSCC, err := parseFixedDigitsInt64(cLine[1:4], "batch_control.service_class_code")
		if err != nil {
			return nil, err
		}
		cCount, err := parseFixedDigitsInt64(cLine[4:10], "batch_control.entry_addenda_count")
		if err != nil {
			return nil, err
		}
		cHash, err := parseFixedDigitsInt64(cLine[10:20], "batch_control.entry_hash")
		if err != nil {
			return nil, err
		}
		cDeb, err := parseFixedDigitsInt64(cLine[20:32], "batch_control.total_debit_minor")
		if err != nil {
			return nil, err
		}
		cCred, err := parseFixedDigitsInt64(cLine[32:44], "batch_control.total_credit_minor")
		if err != nil {
			return nil, err
		}
		cCompID := strings.TrimRight(cLine[44:54], " ")
		cODFI8 := cLine[79:87]
		cBatchNum, err := parseFixedDigitsInt64(cLine[87:94], "batch_control.batch_number")
		if err != nil {
			return nil, err
		}

		if int(cSCC) != batch.Header.ServiceClassCode {
			return nil, fmt.Errorf("%w: batch %d control service_class_code %d != header %d", ErrInvalidNACHA, batch.Header.BatchNumber, cSCC, batch.Header.ServiceClassCode)
		}
		if int(cCount) != calcEntryAddenda {
			return nil, fmt.Errorf("%w: batch %d control entry_addenda_count %d != actual %d", ErrInvalidNACHA, batch.Header.BatchNumber, cCount, calcEntryAddenda)
		}
		if cHash != calcHash {
			return nil, fmt.Errorf("%w: batch %d control entry_hash %010d != computed %010d", ErrInvalidNACHA, batch.Header.BatchNumber, cHash, calcHash)
		}
		if cDeb != calcDebit {
			return nil, fmt.Errorf("%w: batch %d control debit total %d != computed %d", ErrInvalidNACHA, batch.Header.BatchNumber, cDeb, calcDebit)
		}
		if cCred != calcCredit {
			return nil, fmt.Errorf("%w: batch %d control credit total %d != computed %d", ErrInvalidNACHA, batch.Header.BatchNumber, cCred, calcCredit)
		}
		if cODFI8 != batch.Header.ODFIRouting || int(cBatchNum) != batch.Header.BatchNumber {
			return nil, fmt.Errorf("%w: batch %d control ODFI/batch_number mismatch", ErrInvalidNACHA, batch.Header.BatchNumber)
		}

		batch.Control = ACHBatchControl{
			ServiceClassCode:  int(cSCC),
			EntryAddendaCount: int(cCount),
			EntryHash:         cHash,
			TotalDebitMinor:   cDeb,
			TotalCreditMinor:  cCred,
			CompanyID:         cCompID,
			ODFIRouting:       cODFI8,
			BatchNumber:       int(cBatchNum),
		}
		out.Batches = append(out.Batches, batch)
		idx++

		fileEntryAddenda += calcEntryAddenda
		fileEntryHash = (fileEntryHash + calcHash) % nachaEntryHashMod
		fileDebitMinor += calcDebit
		fileCreditMinor += calcCredit
	}

	// Parse and verify Record 9: File Control
	fcLine := lines[endIdx]
	fcBatches, err := parseFixedDigitsInt64(fcLine[1:7], "file_control.batch_count")
	if err != nil {
		return nil, err
	}
	fcBlocks, err := parseFixedDigitsInt64(fcLine[7:13], "file_control.block_count")
	if err != nil {
		return nil, err
	}
	fcCount, err := parseFixedDigitsInt64(fcLine[13:21], "file_control.entry_addenda_count")
	if err != nil {
		return nil, err
	}
	fcHash, err := parseFixedDigitsInt64(fcLine[21:31], "file_control.entry_hash")
	if err != nil {
		return nil, err
	}
	fcDeb, err := parseFixedDigitsInt64(fcLine[31:43], "file_control.total_debit_minor")
	if err != nil {
		return nil, err
	}
	fcCred, err := parseFixedDigitsInt64(fcLine[43:55], "file_control.total_credit_minor")
	if err != nil {
		return nil, err
	}

	expectedBlocks := (len(lines) + 9) / 10
	if int(fcBatches) != len(out.Batches) {
		return nil, fmt.Errorf("%w: file control batch_count %d != actual %d", ErrInvalidNACHA, fcBatches, len(out.Batches))
	}
	if int(fcBlocks) != expectedBlocks {
		return nil, fmt.Errorf("%w: file control block_count %d != expected %d", ErrInvalidNACHA, fcBlocks, expectedBlocks)
	}
	if totalLinesWithPad > len(lines) && totalLinesWithPad != expectedBlocks*10 {
		return nil, fmt.Errorf("%w: padded line count %d != block_count*10 (%d)", ErrInvalidNACHA, totalLinesWithPad, expectedBlocks*10)
	}
	if int(fcCount) != fileEntryAddenda {
		return nil, fmt.Errorf("%w: file control entry_addenda_count %d != computed %d", ErrInvalidNACHA, fcCount, fileEntryAddenda)
	}
	if fcHash != fileEntryHash {
		return nil, fmt.Errorf("%w: file control entry_hash %010d != computed %010d", ErrInvalidNACHA, fcHash, fileEntryHash)
	}
	if fcDeb != fileDebitMinor {
		return nil, fmt.Errorf("%w: file control debit total %d != computed %d", ErrInvalidNACHA, fcDeb, fileDebitMinor)
	}
	if fcCred != fileCreditMinor {
		return nil, fmt.Errorf("%w: file control credit total %d != computed %d", ErrInvalidNACHA, fcCred, fileCreditMinor)
	}

	out.Control = ACHFileControl{
		BatchCount:        int(fcBatches),
		BlockCount:        int(fcBlocks),
		EntryAddendaCount: int(fcCount),
		EntryHash:         fcHash,
		TotalDebitMinor:   fcDeb,
		TotalCreditMinor:  fcCred,
	}
	return out, nil
}

// ============================================================================
// 3. ISO 20022 pain.001.001.09 & camt.053.001.08 XML Engine
// ============================================================================

const (
	ISO20022Pain001Namespace = "urn:iso:std:iso:20022:tech:xsd:pain.001.001.09"
	ISO20022Camt053Namespace = "urn:iso:std:iso:20022:tech:xsd:camt.053.001.08"
)

// ParseMinorAmount parses an exact decimal string (e.g. "1234.56") into int64 minor units
// for currency using pure integer arithmetic (rejecting extra fractional digits beyond CurrencyScale).
func ParseMinorAmount(decimalStr string, currency string) (int64, error) {
	scale, err := CurrencyScale(currency)
	if err != nil {
		return 0, err
	}
	s := strings.TrimSpace(decimalStr)
	if s == "" {
		return 0, fmt.Errorf("%w: empty decimal amount", ErrInvalidISO20022)
	}
	neg := false
	if s[0] == '-' {
		neg = true
		s = s[1:]
	} else if s[0] == '+' {
		s = s[1:]
	}
	if s == "" {
		return 0, fmt.Errorf("%w: invalid decimal amount %q", ErrInvalidISO20022, decimalStr)
	}

	wholePart := s
	fracPart := ""
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		wholePart = s[:dot]
		fracPart = s[dot+1:]
		if strings.IndexByte(fracPart, '.') >= 0 {
			return 0, fmt.Errorf("%w: multiple decimal points in %q", ErrInvalidISO20022, decimalStr)
		}
	}
	if wholePart == "" {
		return 0, fmt.Errorf("%w: missing whole digits in %q", ErrInvalidISO20022, decimalStr)
	}
	if len(fracPart) > scale {
		return 0, fmt.Errorf("%w: fractional precision of %q exceeds %s scale %d", ErrInvalidISO20022, decimalStr, currency, scale)
	}

	val := big.NewInt(0)
	ten := big.NewInt(10)
	for i := 0; i < len(wholePart); i++ {
		c := wholePart[i]
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("%w: invalid digit in %q", ErrInvalidISO20022, decimalStr)
		}
		val.Mul(val, ten)
		val.Add(val, big.NewInt(int64(c-'0')))
	}
	for i := 0; i < scale; i++ {
		val.Mul(val, ten)
		if i < len(fracPart) {
			c := fracPart[i]
			if c < '0' || c > '9' {
				return 0, fmt.Errorf("%w: invalid fractional digit in %q", ErrInvalidISO20022, decimalStr)
			}
			val.Add(val, big.NewInt(int64(c-'0')))
		}
	}
	if neg {
		val.Neg(val)
	}
	if !val.IsInt64() {
		return 0, ErrArithmeticOverflow
	}
	return val.Int64(), nil
}

// formatScaledBigSum formats an exact big.Int scaled by 10^scale as a decimal string.
func formatScaledBigSum(scaled *big.Int, scale int) string {
	if scale <= 0 {
		return scaled.String()
	}
	div := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)
	quo, rem := new(big.Int).QuoRem(scaled, div, new(big.Int))
	return fmt.Sprintf("%s.%0*s", quo.String(), scale, rem.String())
}

// Pain001CreditTransferTx describes one credit transfer leg (CdtTrfTxInf) in a pain.001.001.09 message.
type Pain001CreditTransferTx struct {
	InstructionID   string `json:"instruction_id,omitempty"`
	EndToEndID      string `json:"end_to_end_id"`
	Currency        string `json:"currency"`
	AmountMinor     int64  `json:"amount_minor"`
	CreditorBIC     string `json:"creditor_bic"`
	CreditorName    string `json:"creditor_name"`
	CreditorIBAN    string `json:"creditor_iban"`
	RemittanceUstrd string `json:"remittance_ustrd,omitempty"`
}

// Pain001PaymentInstruction describes a PmtInf batch block within pain.001.001.09.
type Pain001PaymentInstruction struct {
	PaymentInfoID          string                    `json:"payment_info_id"`
	RequestedExecutionDate time.Time                 `json:"requested_execution_date"`
	DebtorName             string                    `json:"debtor_name"`
	DebtorIBAN             string                    `json:"debtor_iban"`
	DebtorBIC              string                    `json:"debtor_bic"`
	Transactions           []Pain001CreditTransferTx `json:"transactions"`
}

// Pain001CreditInitiation configures an ISO 20022 pain.001.001.09 CustomerCreditTransferInitiation message.
// Callers may populate PaymentInstructions for multi-batch initiation or populate the single-batch
// shorthand fields (PaymentInfoID, DebtorName, DebtorIBAN, DebtorBIC, Transactions).
type Pain001CreditInitiation struct {
	MessageID              string                      `json:"message_id"`
	CreationDateTime       time.Time                   `json:"creation_date_time"`
	InitiatingPartyName    string                      `json:"initiating_party_name"`
	PaymentInstructions    []Pain001PaymentInstruction `json:"payment_instructions,omitempty"`
	PaymentInfoID          string                      `json:"payment_info_id,omitempty"`
	RequestedExecutionDate time.Time                   `json:"requested_execution_date,omitempty"`
	DebtorName             string                      `json:"debtor_name,omitempty"`
	DebtorIBAN             string                      `json:"debtor_iban,omitempty"`
	DebtorBIC              string                      `json:"debtor_bic,omitempty"`
	Transactions           []Pain001CreditTransferTx   `json:"transactions,omitempty"`
}

type xmlPain001Document struct {
	XMLName          xml.Name           `xml:"Document"`
	Xmlns            string             `xml:"xmlns,attr"`
	CstmrCdtTrfInitn xmlPain001InitnRoot `xml:"CstmrCdtTrfInitn"`
}

type xmlPain001InitnRoot struct {
	GrpHdr xmlPain001GrpHdr   `xml:"GrpHdr"`
	PmtInf []xmlPain001PmtInf `xml:"PmtInf"`
}

type xmlPain001GrpHdr struct {
	MsgId    string          `xml:"MsgId"`
	CreDtTm  string          `xml:"CreDtTm"`
	NbOfTxs  string          `xml:"NbOfTxs"`
	CtrlSum  string          `xml:"CtrlSum"`
	InitgPty xmlPain001Party `xml:"InitgPty"`
}

type xmlPain001Party struct {
	Nm string `xml:"Nm"`
}

type xmlPain001Acct struct {
	Id xmlPain001AcctID `xml:"Id"`
}

type xmlPain001AcctID struct {
	IBAN string `xml:"IBAN"`
}

type xmlPain001Agent struct {
	FinInstnId xmlPain001FinInstnID `xml:"FinInstnId"`
}

type xmlPain001FinInstnID struct {
	BICFI string `xml:"BICFI"`
}

type xmlPain001DateChoice struct {
	Dt string `xml:"Dt"`
}

type xmlPain001PmtInf struct {
	PmtInfId    string                `xml:"PmtInfId"`
	PmtMtd      string                `xml:"PmtMtd"`
	NbOfTxs     string                `xml:"NbOfTxs"`
	CtrlSum     string                `xml:"CtrlSum"`
	ReqdExctnDt xmlPain001DateChoice  `xml:"ReqdExctnDt"`
	Dbtr        xmlPain001Party       `xml:"Dbtr"`
	DbtrAcct    xmlPain001Acct        `xml:"DbtrAcct"`
	DbtrAgt     xmlPain001Agent       `xml:"DbtrAgt"`
	CdtTrfTxInf []xmlPain001CdtTrfTx  `xml:"CdtTrfTxInf"`
}

type xmlPain001PmtID struct {
	InstrId    string `xml:"InstrId,omitempty"`
	EndToEndId string `xml:"EndToEndId"`
}

type xmlPain001InstdAmt struct {
	Ccy   string `xml:"Ccy,attr"`
	Value string `xml:",chardata"`
}

type xmlPain001Amt struct {
	InstdAmt xmlPain001InstdAmt `xml:"InstdAmt"`
}

type xmlPain001RmtInf struct {
	Ustrd string `xml:"Ustrd,omitempty"`
}

type xmlPain001CdtTrfTx struct {
	PmtId    xmlPain001PmtID   `xml:"PmtId"`
	Amt      xmlPain001Amt     `xml:"Amt"`
	CdtrAgt  xmlPain001Agent   `xml:"CdtrAgt"`
	Cdtr     xmlPain001Party   `xml:"Cdtr"`
	CdtrAcct xmlPain001Acct    `xml:"CdtrAcct"`
	RmtInf   *xmlPain001RmtInf `xml:"RmtInf,omitempty"`
}

// GenerateISO20022Pain001 validates all IBANs, BICs, currencies, and positive minor-unit amounts,
// computes exact integer-scaled CtrlSum strings, and emits UTF-8 pain.001.001.09 XML.
func GenerateISO20022Pain001(msg Pain001CreditInitiation) ([]byte, error) {
	msgID := strings.TrimSpace(msg.MessageID)
	initName := strings.TrimSpace(msg.InitiatingPartyName)
	if msgID == "" || initName == "" {
		return nil, fmt.Errorf("%w: message_id and initiating_party_name are required", ErrInvalidISO20022)
	}

	blocks := msg.PaymentInstructions
	if len(blocks) == 0 && len(msg.Transactions) > 0 {
		pmtID := strings.TrimSpace(msg.PaymentInfoID)
		if pmtID == "" {
			pmtID = msgID + "-PMT-1"
		}
		blocks = []Pain001PaymentInstruction{{
			PaymentInfoID:          pmtID,
			RequestedExecutionDate: msg.RequestedExecutionDate,
			DebtorName:             msg.DebtorName,
			DebtorIBAN:             msg.DebtorIBAN,
			DebtorBIC:              msg.DebtorBIC,
			Transactions:           msg.Transactions,
		}}
	}
	if len(blocks) == 0 {
		return nil, fmt.Errorf("%w: pain.001 requires at least one PmtInf instruction", ErrInvalidISO20022)
	}

	creTime := msg.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}

	// Determine max currency decimal scale across all transactions for exact integer CtrlSum
	maxScale := 2
	for _, b := range blocks {
		for _, tx := range b.Transactions {
			cur := strings.ToUpper(strings.TrimSpace(tx.Currency))
			sc, err := CurrencyScale(cur)
			if err != nil {
				return nil, err
			}
			if sc > maxScale {
				maxScale = sc
			}
		}
	}

	totalTxCount := 0
	grpSumScaled := big.NewInt(0)
	xmlBlocks := make([]xmlPain001PmtInf, 0, len(blocks))

	for bIdx, blk := range blocks {
		pmtInfID := strings.TrimSpace(blk.PaymentInfoID)
		dbtrName := strings.TrimSpace(blk.DebtorName)
		if pmtInfID == "" || dbtrName == "" {
			return nil, fmt.Errorf("%w: PmtInf[%d] requires payment_info_id and debtor_name", ErrInvalidISO20022, bIdx)
		}
		dbtrIBAN, err := normalizeIBANElectronic(blk.DebtorIBAN)
		if err != nil {
			return nil, fmt.Errorf("PmtInf[%d] debtor IBAN: %w", bIdx, err)
		}
		if err := ValidateBIC(blk.DebtorBIC); err != nil {
			return nil, fmt.Errorf("PmtInf[%d] debtor BIC: %w", bIdx, err)
		}
		if len(blk.Transactions) == 0 {
			return nil, fmt.Errorf("%w: PmtInf[%d] contains zero transactions", ErrInvalidISO20022, bIdx)
		}

		execDate := blk.RequestedExecutionDate
		if execDate.IsZero() {
			execDate = creTime
		}

		blkMaxScale := 0
		for _, tx := range blk.Transactions {
			sc, _ := CurrencyScale(tx.Currency)
			if sc > blkMaxScale {
				blkMaxScale = sc
			}
		}
		blkSumScaled := big.NewInt(0)
		xmlTxs := make([]xmlPain001CdtTrfTx, 0, len(blk.Transactions))

		for tIdx, tx := range blk.Transactions {
			if tx.AmountMinor <= 0 {
				return nil, fmt.Errorf("%w: PmtInf[%d] tx[%d] amount_minor (%d) must be > 0", ErrInvalidISO20022, bIdx, tIdx, tx.AmountMinor)
			}
			e2e := strings.TrimSpace(tx.EndToEndID)
			cdtrName := strings.TrimSpace(tx.CreditorName)
			if e2e == "" || cdtrName == "" {
				return nil, fmt.Errorf("%w: PmtInf[%d] tx[%d] requires end_to_end_id and creditor_name", ErrInvalidISO20022, bIdx, tIdx)
			}
			cur := strings.ToUpper(strings.TrimSpace(tx.Currency))
			sc, err := CurrencyScale(cur)
			if err != nil {
				return nil, err
			}
			amtStr, err := FormatMinorAmount(tx.AmountMinor, cur)
			if err != nil {
				return nil, err
			}
			cdtrIBAN, err := normalizeIBANElectronic(tx.CreditorIBAN)
			if err != nil {
				return nil, fmt.Errorf("PmtInf[%d] tx[%d] creditor IBAN: %w", bIdx, tIdx, err)
			}
			if err := ValidateBIC(tx.CreditorBIC); err != nil {
				return nil, fmt.Errorf("PmtInf[%d] tx[%d] creditor BIC: %w", bIdx, tIdx, err)
			}

			// Accumulate exact CtrlSum in integer micro-units
			blkFactor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(blkMaxScale-sc)), nil)
			blkSumScaled.Add(blkSumScaled, new(big.Int).Mul(big.NewInt(tx.AmountMinor), blkFactor))

			grpFactor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(maxScale-sc)), nil)
			grpSumScaled.Add(grpSumScaled, new(big.Int).Mul(big.NewInt(tx.AmountMinor), grpFactor))
			totalTxCount++

			var rmt *xmlPain001RmtInf
			if strings.TrimSpace(tx.RemittanceUstrd) != "" {
				rmt = &xmlPain001RmtInf{Ustrd: strings.TrimSpace(tx.RemittanceUstrd)}
			}
			xmlTxs = append(xmlTxs, xmlPain001CdtTrfTx{
				PmtId: xmlPain001PmtID{
					InstrId:    strings.TrimSpace(tx.InstructionID),
					EndToEndId: e2e,
				},
				Amt: xmlPain001Amt{
					InstdAmt: xmlPain001InstdAmt{
						Ccy:   cur,
						Value: amtStr,
					},
				},
				CdtrAgt:  xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: tx.CreditorBIC}},
				Cdtr:     xmlPain001Party{Nm: cdtrName},
				CdtrAcct: xmlPain001Acct{Id: xmlPain001AcctID{IBAN: cdtrIBAN}},
				RmtInf:   rmt,
			})
		}

		xmlBlocks = append(xmlBlocks, xmlPain001PmtInf{
			PmtInfId:    pmtInfID,
			PmtMtd:      "TRF",
			NbOfTxs:     fmt.Sprintf("%d", len(xmlTxs)),
			CtrlSum:     formatScaledBigSum(blkSumScaled, blkMaxScale),
			ReqdExctnDt: xmlPain001DateChoice{Dt: execDate.UTC().Format("2006-01-02")},
			Dbtr:        xmlPain001Party{Nm: dbtrName},
			DbtrAcct:    xmlPain001Acct{Id: xmlPain001AcctID{IBAN: dbtrIBAN}},
			DbtrAgt:     xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: blk.DebtorBIC}},
			CdtTrfTxInf: xmlTxs,
		})
	}

	doc := xmlPain001Document{
		Xmlns: ISO20022Pain001Namespace,
		CstmrCdtTrfInitn: xmlPain001InitnRoot{
			GrpHdr: xmlPain001GrpHdr{
				MsgId:    msgID,
				CreDtTm:  creTime.UTC().Format("2006-01-02T15:04:05Z"),
				NbOfTxs:  fmt.Sprintf("%d", totalTxCount),
				CtrlSum:  formatScaledBigSum(grpSumScaled, maxScale),
				InitgPty: xmlPain001Party{Nm: initName},
			},
			PmtInf: xmlBlocks,
		},
	}

	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Camt053Entry represents a parsed bank statement entry (<Ntry>) from ISO 20022 camt.053.001.08.
type Camt053Entry struct {
	EntryRef          string    `json:"entry_ref,omitempty"`
	Currency          string    `json:"currency"`
	AmountMinor       int64     `json:"amount_minor"`
	CreditDebitInd    string    `json:"credit_debit_ind"` // "CRDT" or "DBIT"
	SignedAmountMinor int64     `json:"signed_amount_minor"`
	Status            string    `json:"status"`           // "BOOK", "PDNG", etc.
	BookingDate       time.Time `json:"booking_date,omitempty"`
	ValueDate         time.Time `json:"value_date,omitempty"`
	InstructionID     string    `json:"instruction_id,omitempty"`
	EndToEndID        string    `json:"end_to_end_id,omitempty"`
	TxID              string    `json:"tx_id,omitempty"`
	UETR              string    `json:"uetr,omitempty"`
	AcctSvcrRef       string    `json:"acct_svcr_ref,omitempty"`
	DebtorAgentBIC    string    `json:"debtor_agent_bic,omitempty"`
	CreditorAgentBIC  string    `json:"creditor_agent_bic,omitempty"`
	ReturnReasonCode  string    `json:"return_reason_code,omitempty"`
	UnstructuredInfo  string    `json:"unstructured_info,omitempty"`
}

// Camt053Statement represents a parsed ISO 20022 camt.053.001.08 BankToCustomerStatement.
type Camt053Statement struct {
	StatementID         string         `json:"statement_id"`
	CreationDateTime    time.Time      `json:"creation_date_time,omitempty"`
	AccountIBAN         string         `json:"account_iban,omitempty"`
	AccountOtherID      string         `json:"account_other_id,omitempty"`
	ServicerBIC         string         `json:"servicer_bic,omitempty"`
	Currency            string         `json:"currency"`
	OpeningBalanceMinor int64          `json:"opening_balance_minor"`
	OpeningBalanceDate  time.Time      `json:"opening_balance_date,omitempty"`
	ClosingBalanceMinor int64          `json:"closing_balance_minor"`
	ClosingBalanceDate  time.Time      `json:"closing_balance_date,omitempty"`
	NetEntriesMinor     int64          `json:"net_entries_minor"`
	Entries             []Camt053Entry `json:"entries"`
}

type xmlCamt053Document struct {
	XMLName       xml.Name       `xml:"Document"`
	Xmlns         string         `xml:"xmlns,attr,omitempty"`
	BkToCstmrStmt xmlCamt053Root `xml:"BkToCstmrStmt"`
}

type xmlCamt053Root struct {
	GrpHdr *xmlCamt053GrpHdr `xml:"GrpHdr,omitempty"`
	Stmt   []xmlCamt053Stmt  `xml:"Stmt"`
}

type xmlCamt053GrpHdr struct {
	MsgId   string `xml:"MsgId"`
	CreDtTm string `xml:"CreDtTm"`
}

type xmlCamt053Stmt struct {
	Id      string           `xml:"Id"`
	CreDtTm string           `xml:"CreDtTm,omitempty"`
	Acct    xmlCamt053Acct   `xml:"Acct"`
	Bal     []xmlCamt053Bal  `xml:"Bal"`
	Ntry    []xmlCamt053Ntry `xml:"Ntry,omitempty"`
}

type xmlCamt053Acct struct {
	Id   xmlCamt053AcctID `xml:"Id"`
	Ccy  string           `xml:"Ccy,omitempty"`
	Svcr *xmlPain001Agent `xml:"Svcr,omitempty"`
}

type xmlCamt053AcctID struct {
	IBAN string           `xml:"IBAN,omitempty"`
	Othr *xmlPacsAcctOthr `xml:"Othr,omitempty"`
}

type xmlCamt053Bal struct {
	Tp        xmlCamt053BalTp      `xml:"Tp"`
	Amt       xmlPain001InstdAmt   `xml:"Amt"`
	CdtDbtInd string               `xml:"CdtDbtInd"`
	Dt        xmlCamt053DateChoice `xml:"Dt"`
}

type xmlCamt053BalTp struct {
	CdOrPrtry xmlCamt053CdOrPrtry `xml:"CdOrPrtry"`
}

type xmlCamt053CdOrPrtry struct {
	Cd    string `xml:"Cd,omitempty"`
	Prtry string `xml:"Prtry,omitempty"`
}

type xmlCamt053DateChoice struct {
	Dt   string `xml:"Dt,omitempty"`
	DtTm string `xml:"DtTm,omitempty"`
}

// xmlCamt053Status handles both <Sts><Cd>BOOK</Cd></Sts> (camt.053.001.08 EntryStatus1Choice)
// and <Sts>BOOK</Sts> compact representations cleanly.
type xmlCamt053Status struct {
	Cd    string `xml:"Cd,omitempty"`
	Prtry string `xml:"Prtry,omitempty"`
	Text  string `xml:",chardata"`
}

func (s xmlCamt053Status) code() string {
	if c := strings.TrimSpace(s.Cd); c != "" {
		return c
	}
	if p := strings.TrimSpace(s.Prtry); p != "" {
		return p
	}
	return strings.TrimSpace(s.Text)
}

type xmlCamt053Ntry struct {
	NtryRef      string               `xml:"NtryRef,omitempty"`
	Amt          xmlPain001InstdAmt   `xml:"Amt"`
	CdtDbtInd    string               `xml:"CdtDbtInd"`
	Sts          xmlCamt053Status     `xml:"Sts"`
	BookgDt      xmlCamt053DateChoice `xml:"BookgDt"`
	ValDt        xmlCamt053DateChoice `xml:"ValDt"`
	AcctSvcrRef  string               `xml:"AcctSvcrRef,omitempty"`
	AddtlNtryInf string               `xml:"AddtlNtryInf,omitempty"`
	NtryDtls     []xmlCamt053NtryDtls `xml:"NtryDtls,omitempty"`
}

type xmlCamt053NtryDtls struct {
	TxDtls []xmlCamt053TxDtls `xml:"TxDtls,omitempty"`
}

type xmlCamt053RltdAgts struct {
	DbtrAgt *xmlPain001Agent `xml:"DbtrAgt,omitempty"`
	CdtrAgt *xmlPain001Agent `xml:"CdtrAgt,omitempty"`
}

type xmlCamt053TxDtls struct {
	Refs     xmlCamt053Refs      `xml:"Refs"`
	RltdAgts *xmlCamt053RltdAgts `xml:"RltdAgts,omitempty"`
	RtrInf   *xmlCamt053RtrInf   `xml:"RtrInf,omitempty"`
	RmtInf   *xmlPain001RmtInf   `xml:"RmtInf,omitempty"`
}

type xmlCamt053Refs struct {
	MsgId       string `xml:"MsgId,omitempty"`
	AcctSvcrRef string `xml:"AcctSvcrRef,omitempty"`
	PmtInfId    string `xml:"PmtInfId,omitempty"`
	InstrId     string `xml:"InstrId,omitempty"`
	EndToEndId  string `xml:"EndToEndId,omitempty"`
	TxId        string `xml:"TxId,omitempty"`
	UETR        string `xml:"UETR,omitempty"`
}

type xmlCamt053RtrInf struct {
	Rsn xmlCamt053CdOrPrtry `xml:"Rsn"`
}

func parseISO20022DateOrTime(dc xmlCamt053DateChoice) (time.Time, error) {
	if s := strings.TrimSpace(dc.Dt); s != "" {
		return time.Parse("2006-01-02", s)
	}
	if s := strings.TrimSpace(dc.DtTm); s != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t, nil
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t, nil
		}
		return time.Parse("2006-01-02T15:04:05", s)
	}
	return time.Time{}, nil
}

func applySignedInd(amtMinor int64, cdtDbtInd string) (int64, error) {
	switch strings.TrimSpace(cdtDbtInd) {
	case "CRDT":
		return amtMinor, nil
	case "DBIT":
		return -amtMinor, nil
	default:
		return 0, fmt.Errorf("%w: invalid CdtDbtInd %q (expected CRDT or DBIT)", ErrInvalidISO20022, cdtDbtInd)
	}
}

// ParseISO20022Camt053 parses an ISO 20022 camt.053.001.08 BankToCustomerStatement XML document,
// validates the namespace, IBAN or Nostro Othr/Id account, optional Svcr BICFI, currency,
// OPBD/CLBD signed minor-unit balances, optional UETRs, and Ntry details, and strictly enforces
// OpeningBalanceMinor + NetEntriesMinor == ClosingBalanceMinor.
func ParseISO20022Camt053(xmlBytes []byte) (*Camt053Statement, error) {
	var doc xmlCamt053Document
	if err := xml.Unmarshal(xmlBytes, &doc); err != nil {
		return nil, fmt.Errorf("%w: xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Space != ISO20022Camt053Namespace {
		return nil, fmt.Errorf("%w: unexpected XML namespace %q (expected %q)", ErrInvalidISO20022, doc.XMLName.Space, ISO20022Camt053Namespace)
	}
	if len(doc.BkToCstmrStmt.Stmt) == 0 {
		return nil, fmt.Errorf("%w: missing Stmt element", ErrInvalidISO20022)
	}
	return parseXMLCamt053Stmt(doc.BkToCstmrStmt.Stmt[0], false)
}

func parseXMLCamt053Stmt(rawStmt xmlCamt053Stmt, strictScale bool) (*Camt053Statement, error) {
	stmtID := strings.TrimSpace(rawStmt.Id)
	if stmtID == "" {
		return nil, fmt.Errorf("%w: missing Stmt.Id", ErrInvalidISO20022)
	}
	var rawOther string
	if rawStmt.Acct.Id.Othr != nil {
		rawOther = rawStmt.Acct.Id.Othr.Id
	}
	iban, otherID, err := validateAccountChoice(rawStmt.Acct.Id.IBAN, rawOther, "Stmt.Acct")
	if err != nil {
		return nil, err
	}

	var svcrBIC string
	if rawStmt.Acct.Svcr != nil {
		svcrBIC = strings.TrimSpace(rawStmt.Acct.Svcr.FinInstnId.BICFI)
		if svcrBIC != "" {
			if err := ValidateBICFI(svcrBIC); err != nil {
				return nil, fmt.Errorf("%w: Stmt.Acct.Svcr.BICFI: %w", ErrInvalidISO20022, err)
			}
		}
	}

	var creDt time.Time
	if s := strings.TrimSpace(rawStmt.CreDtTm); s != "" {
		if t, err := parseRFC3339Strict(s, "Stmt.CreDtTm"); err == nil {
			creDt = t
		} else if strictScale {
			return nil, err
		}
	}

	stmtCur := strings.ToUpper(strings.TrimSpace(rawStmt.Acct.Ccy))
	if stmtCur != "" {
		if _, err := CurrencyMinorDigits(stmtCur); err != nil {
			return nil, fmt.Errorf("%w: Stmt.Acct.Ccy: %w", ErrInvalidISO20022, err)
		}
	}
	var hasOPBD, hasCLBD bool
	var openingMinor, closingMinor int64
	var openingDt, closingDt time.Time

	for bIdx, b := range rawStmt.Bal {
		code := strings.TrimSpace(b.Tp.CdOrPrtry.Cd)
		ccy := strings.ToUpper(strings.TrimSpace(b.Amt.Ccy))
		if stmtCur == "" {
			stmtCur = ccy
			if _, err := CurrencyMinorDigits(stmtCur); err != nil {
				return nil, fmt.Errorf("%w: Bal[%d].Amt.Ccy: %w", ErrInvalidISO20022, bIdx, err)
			}
		} else if ccy != "" && ccy != stmtCur {
			return nil, fmt.Errorf("%w: balance currency %s != statement currency %s", ErrInvalidISO20022, ccy, stmtCur)
		}
		var amtMinor int64
		if strictScale {
			amtMinor, err = parseNonNegativeMinorAmountExactScale(b.Amt.Value, stmtCur, fmt.Sprintf("Bal[%d].Amt", bIdx))
			if err != nil {
				return nil, err
			}
		} else {
			amtMinor, err = ParseMinorAmount(b.Amt.Value, stmtCur)
			if err != nil {
				return nil, err
			}
			if amtMinor < 0 {
				return nil, fmt.Errorf("%w: negative raw Bal.Amt %d", ErrInvalidISO20022, amtMinor)
			}
		}
		signed, err := applySignedInd(amtMinor, b.CdtDbtInd)
		if err != nil {
			return nil, err
		}
		balDt, err := parseISO20022DateOrTime(b.Dt)
		if err != nil {
			return nil, fmt.Errorf("%w: Bal[%d] invalid Dt: %v", ErrInvalidISO20022, bIdx, err)
		}
		switch code {
		case "OPBD":
			openingMinor = signed
			openingDt = balDt
			hasOPBD = true
		case "CLBD":
			closingMinor = signed
			closingDt = balDt
			hasCLBD = true
		}
	}
	if !hasOPBD || !hasCLBD {
		return nil, fmt.Errorf("%w: both OPBD and CLBD balance blocks are required", ErrInvalidISO20022)
	}

	entries := make([]Camt053Entry, 0, len(rawStmt.Ntry))
	var netEntriesMinor int64

	for nIdx, n := range rawStmt.Ntry {
		ccy := strings.ToUpper(strings.TrimSpace(n.Amt.Ccy))
		if ccy == "" {
			ccy = stmtCur
		}
		if ccy != stmtCur {
			return nil, fmt.Errorf("%w: entry %d currency %s != statement currency %s", ErrInvalidISO20022, nIdx, ccy, stmtCur)
		}
		var amtMinor int64
		if strictScale {
			amtMinor, err = parseStrictMinorAmountExactScale(n.Amt.Value, ccy, fmt.Sprintf("Ntry[%d].Amt", nIdx))
			if err != nil {
				return nil, err
			}
		} else {
			amtMinor, err = ParseMinorAmount(n.Amt.Value, ccy)
			if err != nil {
				return nil, err
			}
			if amtMinor < 0 {
				return nil, fmt.Errorf("%w: entry %d has negative Amt %d", ErrInvalidISO20022, nIdx, amtMinor)
			}
		}
		signed, err := applySignedInd(amtMinor, n.CdtDbtInd)
		if err != nil {
			return nil, err
		}
		sts := strings.ToUpper(n.Sts.code())
		if sts == "" {
			sts = "BOOK"
		}
		if sts != "BOOK" && sts != "PDNG" && sts != "INFO" {
			return nil, fmt.Errorf("%w: entry %d invalid status %q", ErrInvalidISO20022, nIdx, sts)
		}
		bookDt, err := parseISO20022DateOrTime(n.BookgDt)
		if err != nil {
			return nil, fmt.Errorf("%w: entry %d invalid BookgDt: %v", ErrInvalidISO20022, nIdx, err)
		}
		valDt, err := parseISO20022DateOrTime(n.ValDt)
		if err != nil {
			return nil, fmt.Errorf("%w: entry %d invalid ValDt: %v", ErrInvalidISO20022, nIdx, err)
		}

		var instrID, e2e, txID, uetr, svcrRef, dbtrBIC, cdtrBIC, rtrCode, ustrd string
		svcrRef = strings.TrimSpace(n.AcctSvcrRef)
		ustrd = strings.TrimSpace(n.AddtlNtryInf)
		for _, nd := range n.NtryDtls {
			for _, td := range nd.TxDtls {
				if instrID == "" && strings.TrimSpace(td.Refs.InstrId) != "" {
					instrID = strings.TrimSpace(td.Refs.InstrId)
				}
				if e2e == "" && strings.TrimSpace(td.Refs.EndToEndId) != "" {
					e2e = strings.TrimSpace(td.Refs.EndToEndId)
				}
				if txID == "" && strings.TrimSpace(td.Refs.TxId) != "" {
					txID = strings.TrimSpace(td.Refs.TxId)
				}
				if rawUETR := strings.TrimSpace(td.Refs.UETR); rawUETR != "" && uetr == "" {
					if err := ValidateUETR(rawUETR); err != nil {
						return nil, fmt.Errorf("%w: entry %d UETR: %w", ErrInvalidISO20022, nIdx, err)
					}
					uetr = rawUETR
				}
				if svcrRef == "" && strings.TrimSpace(td.Refs.AcctSvcrRef) != "" {
					svcrRef = strings.TrimSpace(td.Refs.AcctSvcrRef)
				}
				if td.RltdAgts != nil {
					if td.RltdAgts.DbtrAgt != nil {
						if b := strings.TrimSpace(td.RltdAgts.DbtrAgt.FinInstnId.BICFI); b != "" && dbtrBIC == "" {
							if err := ValidateBICFI(b); err != nil {
								return nil, fmt.Errorf("%w: entry %d DbtrAgt.BICFI: %w", ErrInvalidISO20022, nIdx, err)
							}
							dbtrBIC = b
						}
					}
					if td.RltdAgts.CdtrAgt != nil {
						if b := strings.TrimSpace(td.RltdAgts.CdtrAgt.FinInstnId.BICFI); b != "" && cdtrBIC == "" {
							if err := ValidateBICFI(b); err != nil {
								return nil, fmt.Errorf("%w: entry %d CdtrAgt.BICFI: %w", ErrInvalidISO20022, nIdx, err)
							}
							cdtrBIC = b
						}
					}
				}
				if rtrCode == "" && td.RtrInf != nil {
					if c := strings.TrimSpace(td.RtrInf.Rsn.Cd); c != "" {
						rtrCode = c
					} else if p := strings.TrimSpace(td.RtrInf.Rsn.Prtry); p != "" {
						rtrCode = p
					}
				}
				if ustrd == "" && td.RmtInf != nil && strings.TrimSpace(td.RmtInf.Ustrd) != "" {
					ustrd = strings.TrimSpace(td.RmtInf.Ustrd)
				}
			}
		}

		if sts == "BOOK" {
			nextNet, ok := safeAddInt64(netEntriesMinor, signed)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			netEntriesMinor = nextNet
		}

		entries = append(entries, Camt053Entry{
			EntryRef:          strings.TrimSpace(n.NtryRef),
			Currency:          ccy,
			AmountMinor:       amtMinor,
			CreditDebitInd:    strings.TrimSpace(n.CdtDbtInd),
			SignedAmountMinor: signed,
			Status:            sts,
			BookingDate:       bookDt,
			ValueDate:         valDt,
			InstructionID:     instrID,
			EndToEndID:        e2e,
			TxID:              txID,
			UETR:              uetr,
			AcctSvcrRef:       svcrRef,
			DebtorAgentBIC:    dbtrBIC,
			CreditorAgentBIC:  cdtrBIC,
			ReturnReasonCode:  rtrCode,
			UnstructuredInfo:  ustrd,
		})
	}

	expectedClosing, ok := safeAddInt64(openingMinor, netEntriesMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	if expectedClosing != closingMinor {
		return nil, fmt.Errorf("%w: balance conservation failed: opening(%d) + net_entries(%d) == %d != closing(%d)",
			ErrInvalidISO20022, openingMinor, netEntriesMinor, expectedClosing, closingMinor)
	}

	return &Camt053Statement{
		StatementID:         stmtID,
		CreationDateTime:    creDt,
		AccountIBAN:         iban,
		AccountOtherID:      otherID,
		ServicerBIC:         svcrBIC,
		Currency:            stmtCur,
		OpeningBalanceMinor: openingMinor,
		OpeningBalanceDate:  openingDt,
		ClosingBalanceMinor: closingMinor,
		ClosingBalanceDate:  closingDt,
		NetEntriesMinor:     netEntriesMinor,
		Entries:             entries,
	}, nil
}

// ============================================================================
// 4. Automated 3-Way Bank-to-Ledger & Loan Reconciliation
// ============================================================================

// SettlementDirection specifies whether an in-transit item is an inbound borrower collection or outbound loan disbursement.
type SettlementDirection string

const (
	SettlementInboundCollection    SettlementDirection = "INBOUND_COLLECTION"    // borrower payment -> +CashInTransit -> +OperatingCash
	SettlementOutboundDisbursement SettlementDirection = "OUTBOUND_DISBURSEMENT" // loan disbursement -> -CashInTransit -> -OperatingCash
)

// PendingSettlementItem describes a pending disbursement or borrower ACH debit collection
// previously posted against CashInTransitAccount in GeneralLedger.
type PendingSettlementItem struct {
	ItemID          string              `json:"item_id"`
	LoanID          string              `json:"loan_id,omitempty"`
	OriginatingTxID string              `json:"originating_tx_id"`
	EndToEndID      string              `json:"end_to_end_id,omitempty"`
	TraceNumber     string              `json:"trace_number,omitempty"`
	AcctSvcrRef     string              `json:"acct_svcr_ref,omitempty"`
	Direction       SettlementDirection `json:"direction"`
	Currency        string              `json:"currency"`
	AmountMinor     int64               `json:"amount_minor"`
}

// ACHReturnNotice represents an ACH Record 7 Type "99" return item for automated reversal processing.
type ACHReturnNotice struct {
	OriginalTraceNumber string `json:"original_trace_number"`
	ReturnReasonCode    string `json:"return_reason_code"` // e.g. "R01", "R02", "R03", "R10", "R29"
	AmountMinor         int64  `json:"amount_minor,omitempty"`
	ReturnTraceNumber   string `json:"return_trace_number,omitempty"`
	AddendaInfo         string `json:"addenda_info,omitempty"`
}

// ExtractACHReturns collects all Addenda Type "99" return notices from a parsed NACHA ACHFile.
func ExtractACHReturns(file *ACHFile) []ACHReturnNotice {
	if file == nil {
		return nil
	}
	var out []ACHReturnNotice
	for _, b := range file.Batches {
		for _, e := range b.Entries {
			for _, a := range e.Addenda {
				if a.TypeCode == ACHAddendaReturnNOC {
					out = append(out, ACHReturnNotice{
						OriginalTraceNumber: a.OriginalTraceNumber,
						ReturnReasonCode:    a.ReturnReasonCode,
						AmountMinor:         e.AmountMinor,
						ReturnTraceNumber:   a.ReturnTraceNumber,
						AddendaInfo:         a.PaymentInfo,
					})
				}
			}
		}
	}
	return out
}

// SettlementReconciliationRequest configures automated 3-way reconciliation across GeneralLedger,
// pending in-transit loan/payment items, an ISO 20022 Camt053Statement, and optional ACH '99' returns.
type SettlementReconciliationRequest struct {
	RunID                  string                  `json:"run_id"`
	OperatingCashAccount   string                  `json:"operating_cash_account"`
	CashInTransitAccount   string                  `json:"cash_in_transit_account"`
	FeeReceivableAccount   string                  `json:"fee_receivable_account,omitempty"`
	FeeIncomeAccount       string                  `json:"fee_income_account,omitempty"`
	NSFFeeMinor            int64                   `json:"nsf_fee_minor,omitempty"`
	PendingItems           []PendingSettlementItem `json:"pending_items"`
	Statement              *Camt053Statement       `json:"statement"`
	ACHReturns             []ACHReturnNotice       `json:"ach_returns,omitempty"`
	ReturnACHFile          *ACHFile                `json:"return_ach_file,omitempty"`
	Servicer               *LoanServicer           `json:"-"`
	PostedAt               time.Time               `json:"posted_at,omitempty"`
}

// SettledReturnOutcome records the immutable reversal and optional NSF fee posted for a returned item.
type SettledReturnOutcome struct {
	Item             PendingSettlementItem `json:"item"`
	ReturnReasonCode string                `json:"return_reason_code"`
	ReversalTxID     string                `json:"reversal_tx_id"`
	NSFFeeTxID       string                `json:"nsf_fee_tx_id,omitempty"`
	NSFFeeMinor      int64                 `json:"nsf_fee_minor,omitempty"`
}

// SettlementReconciliationReport summarizes 3-way Bank-to-Ledger & Loan reconciliation results.
type SettlementReconciliationReport struct {
	RunID                       string                  `json:"run_id"`
	Currency                    string                  `json:"currency"`
	MatchedCount                int                     `json:"matched_count"`
	ReturnedCount               int                     `json:"returned_count"`
	MatchedItems                []PendingSettlementItem `json:"matched_items,omitempty"`
	ReturnedItems               []SettledReturnOutcome  `json:"returned_items,omitempty"`
	UnmatchedBankEntries        []Camt053Entry          `json:"unmatched_bank_entries,omitempty"`
	UnsettledInTransit          []PendingSettlementItem `json:"unsettled_in_transit,omitempty"`
	ClearingTxIDs               []string                `json:"clearing_tx_ids,omitempty"`
	ReversalTxIDs               []string                `json:"reversal_tx_ids,omitempty"`
	NSFFeeTxIDs                 []string                `json:"nsf_fee_tx_ids,omitempty"`
	OperatingCashBalanceMinor   int64                   `json:"operating_cash_balance_minor"`
	StatementClosingMinor       int64                   `json:"statement_closing_minor"`
	CashInTransitBalanceMinor   int64                   `json:"cash_in_transit_balance_minor"`
	LedgerBalanced              bool                    `json:"ledger_balanced"`
	ClosingCashMatchesStatement bool                    `json:"closing_cash_matches_statement"`
}

func expectedSignedCashDelta(item PendingSettlementItem) (int64, error) {
	if item.AmountMinor <= 0 {
		return 0, fmt.Errorf("%w: pending item %q amount_minor must be > 0", ErrReconciliationFailed, item.ItemID)
	}
	switch item.Direction {
	case SettlementInboundCollection:
		return item.AmountMinor, nil
	case SettlementOutboundDisbursement:
		return -item.AmountMinor, nil
	default:
		return 0, fmt.Errorf("%w: pending item %q has invalid direction %q", ErrReconciliationFailed, item.ItemID, item.Direction)
	}
}

func isNSFFeeEligibleReason(code string) bool {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case ACHReturnInsufficientFunds, ACHReturnAccountClosed, ACHReturnNoAccount,
		ACHReturnCustomerNotAuthorized, ACHReturnCorporateNotAuthorized, "AM04", "AC04", "AC01", "MD01":
		return true
	default:
		return code != ""
	}
}

// ReconcileSettlementRun performs automated 3-way reconciliation across GeneralLedger, optional LoanServicer,
// pending Cash-in-Transit settlement items, an ISO 20022 Camt053Statement, and optional ACH '99' returns.
func ReconcileSettlementRun(gl *GeneralLedger, req SettlementReconciliationRequest) (*SettlementReconciliationReport, error) {
	if gl == nil || req.Statement == nil {
		return nil, fmt.Errorf("%w: general ledger and Camt053Statement are required", ErrReconciliationFailed)
	}
	opCash := strings.TrimSpace(req.OperatingCashAccount)
	inTransit := strings.TrimSpace(req.CashInTransitAccount)
	if opCash == "" || inTransit == "" {
		return nil, fmt.Errorf("%w: operating_cash_account and cash_in_transit_account are required", ErrReconciliationFailed)
	}
	if req.NSFFeeMinor < 0 {
		return nil, fmt.Errorf("%w: nsf_fee_minor cannot be negative", ErrReconciliationFailed)
	}
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "recon-" + req.Statement.StatementID
	}
	postedAt := req.PostedAt
	if postedAt.IsZero() {
		postedAt = time.Now().UTC()
	}

	cur := req.Statement.Currency
	if sp, ok := gl.Account(opCash); ok && sp.Currency != cur {
		return nil, fmt.Errorf("%w: operating_cash_account currency %s != statement currency %s", ErrReconciliationFailed, sp.Currency, cur)
	}
	if sp, ok := gl.Account(inTransit); ok && sp.Currency != cur {
		return nil, fmt.Errorf("%w: cash_in_transit_account currency %s != statement currency %s", ErrReconciliationFailed, sp.Currency, cur)
	}

	// Build O(1) lookup index from reference -> pending item index
	refToItem := make(map[string]int, len(req.PendingItems)*3)
	expectedSign := make([]int64, len(req.PendingItems))
	for i, it := range req.PendingItems {
		if it.Currency != "" && strings.ToUpper(strings.TrimSpace(it.Currency)) != cur {
			return nil, fmt.Errorf("%w: pending item %q currency %s != %s", ErrReconciliationFailed, it.ItemID, it.Currency, cur)
		}
		sd, err := expectedSignedCashDelta(it)
		if err != nil {
			return nil, err
		}
		expectedSign[i] = sd
		for _, k := range []string{strings.TrimSpace(it.EndToEndID), strings.TrimSpace(it.TraceNumber), strings.TrimSpace(it.AcctSvcrRef), strings.TrimSpace(it.ItemID)} {
			if k != "" {
				if _, exists := refToItem[k]; !exists {
					refToItem[k] = i
				}
			}
		}
	}

	// Merge explicit ACHReturns and ReturnACHFile returns
	allACHReturns := make([]ACHReturnNotice, 0, len(req.ACHReturns))
	allACHReturns = append(allACHReturns, req.ACHReturns...)
	if req.ReturnACHFile != nil {
		allACHReturns = append(allACHReturns, ExtractACHReturns(req.ReturnACHFile)...)
	}

	itemReturnedReason := make(map[int]string)
	for _, rn := range allACHReturns {
		key := strings.TrimSpace(rn.OriginalTraceNumber)
		if idx, ok := refToItem[key]; ok {
			if rn.AmountMinor > 0 && rn.AmountMinor != req.PendingItems[idx].AmountMinor {
				continue
			}
			itemReturnedReason[idx] = rn.ReturnReasonCode
		}
	}

	// Match Camt053 entries against pending items (both primary settlements and camt.053 return entries)
	itemSettledEntryIdx := make(map[int]int, len(req.PendingItems))
	itemBankReturnEntryIdx := make(map[int]int)
	bankEntryUsed := make([]bool, len(req.Statement.Entries))

	lookupItem := func(e Camt053Entry) (int, bool) {
		for _, k := range []string{e.EndToEndID, e.AcctSvcrRef, e.EntryRef} {
			if k != "" {
				if idx, ok := refToItem[k]; ok {
					return idx, true
				}
			}
		}
		return -1, false
	}

	for bIdx, be := range req.Statement.Entries {
		if be.Status != "" && be.Status != "BOOK" {
			continue
		}
		pIdx, found := lookupItem(be)
		if !found {
			continue
		}
		// Is this bank entry a return entry (has ReturnReasonCode or opposite sign for an ACH-returned item)?
		if be.ReturnReasonCode != "" && be.SignedAmountMinor == -expectedSign[pIdx] {
			if _, taken := itemBankReturnEntryIdx[pIdx]; !taken {
				itemBankReturnEntryIdx[pIdx] = bIdx
				itemReturnedReason[pIdx] = be.ReturnReasonCode
				bankEntryUsed[bIdx] = true
				continue
			}
		}
		if be.SignedAmountMinor == expectedSign[pIdx] {
			if _, taken := itemSettledEntryIdx[pIdx]; !taken {
				itemSettledEntryIdx[pIdx] = bIdx
				bankEntryUsed[bIdx] = true
				continue
			}
		}
		if reason, hasACHRet := itemReturnedReason[pIdx]; hasACHRet && reason != "" && be.SignedAmountMinor == -expectedSign[pIdx] {
			if _, taken := itemBankReturnEntryIdx[pIdx]; !taken {
				itemBankReturnEntryIdx[pIdx] = bIdx
				bankEntryUsed[bIdx] = true
				continue
			}
		}
	}

	rep := &SettlementReconciliationReport{
		RunID:                 runID,
		Currency:              cur,
		StatementClosingMinor: req.Statement.ClosingBalanceMinor,
	}

	for pIdx, item := range req.PendingItems {
		retReason, isReturned := itemReturnedReason[pIdx]
		_, hasBankSettle := itemSettledEntryIdx[pIdx]
		_, hasBankRetLeg := itemBankReturnEntryIdx[pIdx]

		if isReturned {
			// If the bank statement booked BOTH the provisional settlement leg AND the return leg,
			// post both cash clearing legs so OperatingCash and CashInTransit mirror the bank's ledger trail.
			if hasBankSettle && hasBankRetLeg {
				provTxID := fmt.Sprintf("%s-clear-prov-%s", runID, item.ItemID)
				if err := postCashInTransitClearing(gl, provTxID, opCash, inTransit, cur, expectedSign[pIdx], item, postedAt); err != nil {
					return nil, err
				}
				rep.ClearingTxIDs = append(rep.ClearingTxIDs, provTxID)

				retClearTxID := fmt.Sprintf("%s-clear-ret-%s", runID, item.ItemID)
				if err := postCashInTransitClearing(gl, retClearTxID, opCash, inTransit, cur, -expectedSign[pIdx], item, postedAt); err != nil {
					return nil, err
				}
				rep.ClearingTxIDs = append(rep.ClearingTxIDs, retClearTxID)
			}

			// Reverse the originating CashInTransit <-> Loan/Subledger journal entry immutably
			origTxID := strings.TrimSpace(item.OriginatingTxID)
			if origTxID == "" {
				return nil, fmt.Errorf("%w: returned item %q missing originating_tx_id", ErrReconciliationFailed, item.ItemID)
			}
			revTxID := fmt.Sprintf("%s-rev-%s", runID, item.ItemID)
			reasonDesc := fmt.Sprintf("ACH/bank return %s on item %s", retReason, item.ItemID)
			if _, err := gl.ReverseTransaction(origTxID, revTxID, reasonDesc, postedAt); err != nil {
				return nil, err
			}
			rep.ReversalTxIDs = append(rep.ReversalTxIDs, revTxID)

			outcome := SettledReturnOutcome{
				Item:             item,
				ReturnReasonCode: retReason,
				ReversalTxID:     revTxID,
			}

			// Assess optional NSF fee on returned inbound borrower collections
			if req.NSFFeeMinor > 0 && item.Direction == SettlementInboundCollection && isNSFFeeEligibleReason(retReason) {
				feeRec := strings.TrimSpace(req.FeeReceivableAccount)
				feeInc := strings.TrimSpace(req.FeeIncomeAccount)
				if feeRec == "" || feeInc == "" {
					return nil, fmt.Errorf("%w: fee_receivable_account and fee_income_account required when nsf_fee_minor > 0", ErrReconciliationFailed)
				}
				nsfTxID := fmt.Sprintf("%s-nsf-%s", runID, item.ItemID)
				_, err := gl.CommitTransaction(Transaction{
					TxID:           nsfTxID,
					IdempotencyKey: nsfTxID,
					ExternalRef:    item.TraceNumber,
					Description:    fmt.Sprintf("NSF return fee (%s) item %s", retReason, item.ItemID),
					Timestamp:      postedAt,
					Postings: []Posting{
						{AccountID: feeRec, Type: EntryDebit, AmountCents: req.NSFFeeMinor, Currency: cur, Memo: "NSF fee receivable " + item.LoanID},
						{AccountID: feeInc, Type: EntryCredit, AmountCents: req.NSFFeeMinor, Currency: cur, Memo: "NSF fee income " + item.LoanID},
					},
				})
				if err != nil {
					return nil, err
				}
				outcome.NSFFeeTxID = nsfTxID
				outcome.NSFFeeMinor = req.NSFFeeMinor
				rep.NSFFeeTxIDs = append(rep.NSFFeeTxIDs, nsfTxID)
			}

			if req.Servicer != nil && item.LoanID != "" {
				req.Servicer.applyReturnedSettlementToLoan(item, outcome.NSFFeeMinor)
			}

			rep.ReturnedCount++
			rep.ReturnedItems = append(rep.ReturnedItems, outcome)
			continue
		}

		if hasBankSettle {
			clearTxID := fmt.Sprintf("%s-clear-%s", runID, item.ItemID)
			if err := postCashInTransitClearing(gl, clearTxID, opCash, inTransit, cur, expectedSign[pIdx], item, postedAt); err != nil {
				return nil, err
			}
			rep.ClearingTxIDs = append(rep.ClearingTxIDs, clearTxID)
			rep.MatchedCount++
			rep.MatchedItems = append(rep.MatchedItems, item)
			continue
		}

		// Neither settled nor returned yet: remains in CashInTransit
		rep.UnsettledInTransit = append(rep.UnsettledInTransit, item)
	}

	for bIdx, be := range req.Statement.Entries {
		if !bankEntryUsed[bIdx] {
			rep.UnmatchedBankEntries = append(rep.UnmatchedBankEntries, be)
		}
	}

	tb, err := gl.TrialBalance(cur)
	if err != nil {
		return nil, err
	}
	rep.OperatingCashBalanceMinor = gl.Balance(opCash)
	rep.CashInTransitBalanceMinor = gl.Balance(inTransit)
	rep.LedgerBalanced = tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor
	rep.ClosingCashMatchesStatement = rep.OperatingCashBalanceMinor == req.Statement.ClosingBalanceMinor
	return rep, nil
}

func postCashInTransitClearing(
	gl *GeneralLedger,
	txID string,
	operatingCashAcc string,
	cashInTransitAcc string,
	currency string,
	signedCashDelta int64,
	item PendingSettlementItem,
	postedAt time.Time,
) error {
	ref := item.EndToEndID
	if ref == "" {
		ref = item.TraceNumber
	}
	var postings []Posting
	if signedCashDelta > 0 {
		// Inbound collection cleared: Dr OperatingCash / Cr CashInTransit
		postings = []Posting{
			{AccountID: operatingCashAcc, Type: EntryDebit, AmountCents: signedCashDelta, Currency: currency, Memo: "settled inbound " + item.ItemID},
			{AccountID: cashInTransitAcc, Type: EntryCredit, AmountCents: signedCashDelta, Currency: currency, Memo: "clear in-transit " + item.ItemID},
		}
	} else {
		amt := -signedCashDelta
		// Outbound disbursement cleared: Dr CashInTransit / Cr OperatingCash
		postings = []Posting{
			{AccountID: cashInTransitAcc, Type: EntryDebit, AmountCents: amt, Currency: currency, Memo: "clear outbound in-transit " + item.ItemID},
			{AccountID: operatingCashAcc, Type: EntryCredit, AmountCents: amt, Currency: currency, Memo: "settled outbound " + item.ItemID},
		}
	}
	_, err := gl.CommitTransaction(Transaction{
		TxID:           txID,
		IdempotencyKey: txID,
		ExternalRef:    ref,
		Description:    "bank settlement clearing " + item.ItemID,
		Postings:       postings,
		Timestamp:      postedAt,
	})
	return err
}
