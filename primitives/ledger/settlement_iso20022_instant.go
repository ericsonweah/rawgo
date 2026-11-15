package ledger

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ============================================================================
// 1. ISO 20022 Instant Clearing Namespaces, Limits, Reason Codes & Errors
// ============================================================================

const (
	// ISO20022Pacs008Namespace is the canonical ISO 20022 FIToFICustomerCreditTransferV08 XML namespace (FedNow / RTP).
	ISO20022Pacs008Namespace = "urn:iso:std:iso:20022:tech:xsd:pacs.008.001.08"
	// ISO20022Pacs002Namespace is the canonical ISO 20022 FIToFIPaymentStatusReportV10 XML namespace.
	ISO20022Pacs002Namespace = "urn:iso:std:iso:20022:tech:xsd:pacs.002.001.10"
	// ISO20022Pacs004Namespace is the canonical ISO 20022 PaymentReturnV09 XML namespace.
	ISO20022Pacs004Namespace = "urn:iso:std:iso:20022:tech:xsd:pacs.004.001.09"
)

// InstantClearingNetwork identifies a real-time gross/prefunded instant clearing rail.
type InstantClearingNetwork string

const (
	// ClearingFedNow identifies the Federal Reserve FedNow Service ("FDW").
	ClearingFedNow InstantClearingNetwork = "FDW"
	// ClearingRTP identifies The Clearing House Real-Time Payments network ("RTP").
	ClearingRTP InstantClearingNetwork = "RTP"
)

const (
	// FedNowDefaultLimitMinor is the standard $1,000,000.00 (100,000,000 cents) FedNow per-transaction value limit.
	FedNowDefaultLimitMinor int64 = 1_000_000_00
	// RTPDefaultLimitMinor is the standard $10,000,000.00 (1,000,000,000 cents) TCH RTP per-transaction value limit.
	RTPDefaultLimitMinor int64 = 10_000_000_00
)

// ISO 20022 pacs.002.001.10 ExternalPaymentTransactionStatus1Code / GroupStatus constants.
const (
	InstantStatusAcceptedTech     = "ACCP" // AcceptedTechnicalValidation
	InstantStatusSettled          = "ACSC" // AcceptedSettlementCompleted (interbank finality)
	InstantStatusAcceptedCustomer = "ACCC" // AcceptedSettlementCompletedCreditorAccount
	InstantStatusPending          = "PDNG" // Pending
	InstantStatusRejected         = "RJCT" // Rejected
	InstantStatusPartiallyAccept  = "PART" // PartiallyAccepted (mixed batch status)
)

// ISO 20022 ExternalStatusReason1Code & ExternalReturnReason1Code constants for FedNow / RTP.
const (
	ReasonIncorrectAccount               = "AC01" // IncorrectAccountNumber
	ReasonClosedAccount                  = "AC04" // ClosedAccountNumber
	ReasonInsufficientPrefundedLiquidity = "AM04" // InsufficientFunds / Prefunded Reserve Liquidity
	ReasonAmountLimitExceeded            = "AM02" // NotAllowedAmount (exceeds network / profile value limit)
	ReasonTransactionForbidden           = "AG01" // TransactionForbidden
	ReasonTimeout                        = "AB05" // TimeoutCreditorAgent (sub-second SLA expired)
	ReasonRegulatoryBlocked              = "RR04" // RegulatoryReason
	ReasonCustomerReturnRequest          = "MD06" // RefundRequestByEndCustomer
	ReasonFraudulentOrigin               = "FRAD" // FraudulentOrigin
	ReasonDuplicatePayment               = "DUPL" // DuplicatePayment
	ReasonFollowingCancellationRequest   = "FOCR" // FollowingCancellationRequest (return following camt.056 recall)
)

// InstantTransferState tracks the lifecycle state of a UETR on InstantPaymentRail.
type InstantTransferState string

const (
	InstantStatePending           InstantTransferState = "PENDING"
	InstantStateSettled           InstantTransferState = "SETTLED"
	InstantStateRejected          InstantTransferState = "REJECTED"
	InstantStateReturned          InstantTransferState = "RETURNED"
	InstantStatePartiallyReturned InstantTransferState = "PARTIALLY_RETURNED"
)

// InstantTransferDirection distinguishes outbound originations from inbound receipts on InstantPaymentRail.
type InstantTransferDirection string

const (
	InstantDirectionOutbound InstantTransferDirection = "OUTBOUND"
	InstantDirectionInbound  InstantTransferDirection = "INBOUND"
)

var (
	// ErrInvalidUETR indicates a string is not a canonical lowercase 36-char RFC 4122 UUIDv4.
	ErrInvalidUETR = errors.New("ledger: invalid RFC 4122 UUIDv4 UETR")
	// ErrInstantConflict indicates an idempotent UETR or RtrId was reused with conflicting parameters or invalid state transition.
	ErrInstantConflict = errors.New("ledger: instant payment UETR or return ID conflict")
	// ErrInsufficientPrefundedLiquidity indicates AvailableLiquidityMinor() is below the outbound/return transfer amount (AM04).
	ErrInsufficientPrefundedLiquidity = errors.New("ledger: insufficient prefunded instant clearing reserve liquidity (AM04)")
	// ErrInstantAmountLimitExceeded indicates a transaction exceeds the FedNow/RTP or configured MaxTxAmountMinor limit (AM02).
	ErrInstantAmountLimitExceeded = errors.New("ledger: instant transfer exceeds network transaction limit (AM02)")
	// ErrInstantTransferNotFound indicates the referenced OrgnlUETR does not exist on InstantPaymentRail.
	ErrInstantTransferNotFound = errors.New("ledger: instant transfer UETR not found")
	// ErrInvalidInstantRailConfig indicates missing or invalid accounts, network, routing, or currency in InstantRailConfig.
	ErrInvalidInstantRailConfig = errors.New("ledger: invalid InstantPaymentRail configuration")
	// ErrInvalidInstantReturn indicates a pacs.004 return references an unsettled UETR or exceeds the settled amount.
	ErrInvalidInstantReturn = errors.New("ledger: invalid post-settlement instant payment return")
)

// ============================================================================
// 2. RFC 4122 UUIDv4 UETR (Unique End-to-End Transaction Reference)
// ============================================================================

func formatUUIDv4Bytes(raw16 []byte) string {
	var b [16]byte
	copy(b[:], raw16[:16])
	// Set RFC 4122 version 4 (0100xxxx) and variant 1 (10xxxxxx)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80

	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:])
}

func isLowerHexByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
}

// ValidateUETR strictly validates that uetr is a canonical lowercase 36-character RFC 4122 UUIDv4
// matching [0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}.
func ValidateUETR(uetr string) error {
	if len(uetr) != 36 {
		return fmt.Errorf("%w: length %d != 36", ErrInvalidUETR, len(uetr))
	}
	for i := 0; i < 36; i++ {
		c := uetr[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return fmt.Errorf("%w: expected '-' at index %d", ErrInvalidUETR, i)
			}
		case 14:
			if c != '4' {
				return fmt.Errorf("%w: expected UUID version '4' at index 14, got %q", ErrInvalidUETR, c)
			}
		case 19:
			if c != '8' && c != '9' && c != 'a' && c != 'b' {
				return fmt.Errorf("%w: expected RFC 4122 variant [89ab] at index 19, got %q", ErrInvalidUETR, c)
			}
		default:
			if !isLowerHexByte(c) {
				return fmt.Errorf("%w: invalid lowercase hex character %q at index %d", ErrInvalidUETR, c, i)
			}
		}
	}
	return nil
}

// GenerateUETR generates a cryptographically random RFC 4122 UUIDv4 UETR using crypto/rand.
func GenerateUETR() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("ledger: crypto/rand UETR generation failed: %w", err)
	}
	return formatUUIDv4Bytes(raw[:]), nil
}

// DeterministicUETR derives a canonical RFC 4122 UUIDv4 UETR deterministically from seed via SHA-256.
func DeterministicUETR(seed string) string {
	sum := sha256.Sum256([]byte("rawgo.iso20022.uetr.v4:" + seed))
	return formatUUIDv4Bytes(sum[:16])
}

// ============================================================================
// 3. Shared ISO 20022 Instant Agent, Account & Strict Amount Helpers
// ============================================================================

// PacsAgent identifies an instructing or instructed financial institution via 9-digit ABA routing
// (ClrSysMmbId/MmbId) and/or ISO 9362 BICFI. At least one identifier is required on every agent.
type PacsAgent struct {
	ABARouting string `json:"aba_routing,omitempty"`
	BICFI      string `json:"bicfi,omitempty"`
}

func normalizeAndValidatePacsAgent(agent PacsAgent, fieldName string) (PacsAgent, error) {
	aba := strings.TrimSpace(agent.ABARouting)
	bic := strings.TrimSpace(agent.BICFI)
	if aba == "" && bic == "" {
		return PacsAgent{}, fmt.Errorf("%w: %s requires at least one of ABARouting or BICFI", ErrInvalidISO20022, fieldName)
	}
	if aba != "" {
		if err := ValidateABARoutingNumber(aba); err != nil {
			return PacsAgent{}, fmt.Errorf("%w: %s ABA: %w", ErrInvalidISO20022, fieldName, err)
		}
	}
	if bic != "" {
		if err := ValidateBIC(bic); err != nil {
			return PacsAgent{}, fmt.Errorf("%w: %s BICFI: %w", ErrInvalidISO20022, fieldName, err)
		}
	}
	return PacsAgent{ABARouting: aba, BICFI: bic}, nil
}

func validateClearingNetwork(net InstantClearingNetwork) (InstantClearingNetwork, error) {
	n := InstantClearingNetwork(strings.ToUpper(strings.TrimSpace(string(net))))
	switch n {
	case ClearingFedNow, ClearingRTP:
		return n, nil
	default:
		return "", fmt.Errorf("%w: unsupported instant clearing network %q (expected FDW or RTP)", ErrInvalidISO20022, net)
	}
}

func defaultNetworkLimitMinor(net InstantClearingNetwork) int64 {
	if net == ClearingRTP {
		return RTPDefaultLimitMinor
	}
	return FedNowDefaultLimitMinor
}

func effectiveLimitMinor(net InstantClearingNetwork, customMaxMinor int64) int64 {
	if customMaxMinor > 0 {
		return customMaxMinor
	}
	return defaultNetworkLimitMinor(net)
}

func parsePositiveISO20022Amount(raw string, currency string, fieldName string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("%w: empty %s", ErrInvalidISO20022, fieldName)
	}
	if s[0] == '-' || s[0] == '+' {
		return 0, fmt.Errorf("%w: signed amount %q not allowed in %s", ErrInvalidISO20022, raw, fieldName)
	}
	minor, err := ParseMinorAmount(s, currency)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", fieldName, err)
	}
	if minor <= 0 {
		return 0, fmt.Errorf("%w: %s (%q) must be strictly > 0", ErrInvalidISO20022, fieldName, raw)
	}
	return minor, nil
}

func parseStrictPositiveCount(raw string, fieldName string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("%w: missing %s", ErrInvalidISO20022, fieldName)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("%w: invalid %s %q", ErrInvalidISO20022, fieldName, raw)
		}
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%w: %s %q must be >= 1", ErrInvalidISO20022, fieldName, raw)
	}
	return n, nil
}

func parseISODateStrict(raw string, fieldName string) (string, error) {
	s := strings.TrimSpace(raw)
	if len(s) != 10 {
		return "", fmt.Errorf("%w: %s %q must be YYYY-MM-DD", ErrInvalidISO20022, fieldName, raw)
	}
	if _, err := time.Parse("2006-01-02", s); err != nil {
		return "", fmt.Errorf("%w: invalid %s %q: %v", ErrInvalidISO20022, fieldName, raw, err)
	}
	return s, nil
}

func parseRFC3339Strict(raw string, fieldName string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, fmt.Errorf("%w: missing %s", ErrInvalidISO20022, fieldName)
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: invalid RFC3339 timestamp in %s (%q): %v", ErrInvalidISO20022, fieldName, raw, err)
	}
	return t, nil
}

func formatRFC3339UTC(t time.Time) string {
	u := t.UTC()
	if u.Nanosecond() != 0 {
		return u.Format(time.RFC3339Nano)
	}
	return u.Format(time.RFC3339)
}

func validateAccountChoice(ibanRaw, otherRaw, fieldName string) (iban string, other string, err error) {
	ib := strings.TrimSpace(ibanRaw)
	ot := strings.TrimSpace(otherRaw)
	if ib == "" && ot == "" {
		return "", "", fmt.Errorf("%w: %s requires either IBAN or Othr/Id", ErrInvalidISO20022, fieldName)
	}
	if ib != "" && ot != "" {
		return "", "", fmt.Errorf("%w: %s cannot specify both IBAN and Othr/Id", ErrInvalidISO20022, fieldName)
	}
	if ib != "" {
		normIBAN, err := normalizeIBANElectronic(ib)
		if err != nil {
			return "", "", fmt.Errorf("%w: %s IBAN: %w", ErrInvalidISO20022, fieldName, err)
		}
		return normIBAN, "", nil
	}
	return "", ot, nil
}

// Shared XML structs for pacs.008 / pacs.002 / pacs.004

type xmlActiveCurrencyAndAmt struct {
	Ccy   string `xml:"Ccy,attr"`
	Value string `xml:",chardata"`
}

type xmlClrSysID struct {
	Cd string `xml:"Cd,omitempty"`
}

type xmlClrSysMmbID struct {
	ClrSysId *xmlClrSysID `xml:"ClrSysId,omitempty"`
	MmbId    string       `xml:"MmbId"`
}

type xmlPacsFinInstnID struct {
	BICFI       string          `xml:"BICFI,omitempty"`
	ClrSysMmbId *xmlClrSysMmbID `xml:"ClrSysMmbId,omitempty"`
}

type xmlPacsAgent struct {
	FinInstnId xmlPacsFinInstnID `xml:"FinInstnId"`
}

func toXMLPacsAgent(a PacsAgent) xmlPacsAgent {
	var mmb *xmlClrSysMmbID
	if a.ABARouting != "" {
		mmb = &xmlClrSysMmbID{
			ClrSysId: &xmlClrSysID{Cd: "USABA"},
			MmbId:    a.ABARouting,
		}
	}
	return xmlPacsAgent{
		FinInstnId: xmlPacsFinInstnID{
			BICFI:       a.BICFI,
			ClrSysMmbId: mmb,
		},
	}
}

func fromXMLPacsAgent(xa xmlPacsAgent, fieldName string) (PacsAgent, error) {
	var aba string
	if xa.FinInstnId.ClrSysMmbId != nil {
		aba = xa.FinInstnId.ClrSysMmbId.MmbId
	}
	return normalizeAndValidatePacsAgent(PacsAgent{
		ABARouting: aba,
		BICFI:      xa.FinInstnId.BICFI,
	}, fieldName)
}

type xmlPacsSttlmInf struct {
	SttlmMtd string       `xml:"SttlmMtd"`
	ClrSys   *xmlClrSysID `xml:"ClrSys,omitempty"`
}

type xmlPacsAcctOthr struct {
	Id string `xml:"Id"`
}

type xmlPacsAcctID struct {
	IBAN string           `xml:"IBAN,omitempty"`
	Othr *xmlPacsAcctOthr `xml:"Othr,omitempty"`
}

type xmlPacsAcct struct {
	Id xmlPacsAcctID `xml:"Id"`
}

func toXMLPacsAcct(iban, other string) xmlPacsAcct {
	if iban != "" {
		return xmlPacsAcct{Id: xmlPacsAcctID{IBAN: iban}}
	}
	return xmlPacsAcct{Id: xmlPacsAcctID{Othr: &xmlPacsAcctOthr{Id: other}}}
}

func fromXMLPacsAcct(xa xmlPacsAcct, fieldName string) (string, string, error) {
	var other string
	if xa.Id.Othr != nil {
		other = xa.Id.Othr.Id
	}
	return validateAccountChoice(xa.Id.IBAN, other, fieldName)
}

// ============================================================================
// 4. pacs.008.001.08 — FIToFICustomerCreditTransfer (FedNow / RTP Profile)
// ============================================================================

// Pacs008TxInfo represents one CdtTrfTxInf element inside an ISO 20022 pacs.008.001.08 message.
type Pacs008TxInfo struct {
	InstructionID        string    `json:"instruction_id,omitempty"`
	EndToEndID           string    `json:"end_to_end_id"`
	UETR                 string    `json:"uetr"`
	ServiceLevelCode     string    `json:"service_level_code,omitempty"`     // defaults to "SDVA"
	LocalInstrumentPrtry string    `json:"local_instrument_prtry,omitempty"` // defaults to "INST"
	Currency             string    `json:"currency"`
	AmountMinor          int64     `json:"amount_minor"`
	AcceptanceDateTime   time.Time `json:"acceptance_date_time,omitempty"`
	ChargeBearer         string    `json:"charge_bearer,omitempty"` // defaults to "SLEV"
	InstructingAgent     PacsAgent `json:"instructing_agent"`
	InstructedAgent      PacsAgent `json:"instructed_agent"`
	DebtorName           string    `json:"debtor_name"`
	DebtorIBAN           string    `json:"debtor_iban,omitempty"`
	DebtorAccountOther   string    `json:"debtor_account_other,omitempty"`
	CreditorName         string    `json:"creditor_name"`
	CreditorIBAN         string    `json:"creditor_iban,omitempty"`
	CreditorAccountOther string    `json:"creditor_account_other,omitempty"`
	PurposeCode          string    `json:"purpose_code,omitempty"`
	RemittanceUstrd      string    `json:"remittance_ustrd,omitempty"`
}

// DebtorAccountKey returns the normalized DebtorIBAN or DebtorAccountOther identifier.
func (tx Pacs008TxInfo) DebtorAccountKey() string {
	if ib := strings.TrimSpace(tx.DebtorIBAN); ib != "" {
		if norm, err := normalizeIBANElectronic(ib); err == nil {
			return norm
		}
		return strings.ReplaceAll(ib, " ", "")
	}
	return strings.TrimSpace(tx.DebtorAccountOther)
}

// CreditorAccountKey returns the normalized CreditorIBAN or CreditorAccountOther identifier.
func (tx Pacs008TxInfo) CreditorAccountKey() string {
	if ib := strings.TrimSpace(tx.CreditorIBAN); ib != "" {
		if norm, err := normalizeIBANElectronic(ib); err == nil {
			return norm
		}
		return strings.ReplaceAll(ib, " ", "")
	}
	return strings.TrimSpace(tx.CreditorAccountOther)
}

// Pacs008CreditTransfer represents an ISO 20022 pacs.008.001.08 FIToFICustomerCreditTransfer message.
type Pacs008CreditTransfer struct {
	MessageID                 string                 `json:"message_id"`
	CreationDateTime          time.Time              `json:"creation_date_time"`
	NumberOfTransactions      int                    `json:"number_of_transactions,omitempty"`
	TotalInterbankSettleMinor int64                  `json:"total_interbank_settle_minor,omitempty"`
	Currency                  string                 `json:"currency"`
	InterbankSettlementDate   string                 `json:"interbank_settlement_date"`   // YYYY-MM-DD
	SettlementMethod          string                 `json:"settlement_method,omitempty"` // defaults to "CLRG"
	ClearingSystem            InstantClearingNetwork `json:"clearing_system"`             // "FDW" or "RTP"
	MaxTxAmountMinor          int64                  `json:"max_tx_amount_minor,omitempty"`
	Transactions              []Pacs008TxInfo        `json:"transactions"`
}

type xmlPacs008Document struct {
	XMLName           xml.Name       `xml:"Document"`
	Xmlns             string         `xml:"xmlns,attr"`
	FIToFICstmrCdtTrf xmlPacs008Root `xml:"FIToFICstmrCdtTrf"`
}

type xmlPacs008Root struct {
	GrpHdr      xmlPacs008GrpHdr      `xml:"GrpHdr"`
	CdtTrfTxInf []xmlPacs008CdtTrfTx `xml:"CdtTrfTxInf"`
}

type xmlPacs008GrpHdr struct {
	MsgId             string                  `xml:"MsgId"`
	CreDtTm           string                  `xml:"CreDtTm"`
	NbOfTxs           string                  `xml:"NbOfTxs"`
	TtlIntrBkSttlmAmt xmlActiveCurrencyAndAmt `xml:"TtlIntrBkSttlmAmt"`
	IntrBkSttlmDt     string                  `xml:"IntrBkSttlmDt"`
	SttlmInf          xmlPacsSttlmInf         `xml:"SttlmInf"`
}

type xmlPacs008PmtID struct {
	InstrId    string `xml:"InstrId,omitempty"`
	EndToEndId string `xml:"EndToEndId"`
	UETR       string `xml:"UETR"`
}

type xmlPacs008SvcLvl struct {
	Cd string `xml:"Cd"`
}

type xmlPacs008LclInstrm struct {
	Prtry string `xml:"Prtry"`
}

type xmlPacs008PmtTpInf struct {
	SvcLvl    xmlPacs008SvcLvl    `xml:"SvcLvl"`
	LclInstrm xmlPacs008LclInstrm `xml:"LclInstrm"`
}

type xmlPacs008Purp struct {
	Cd string `xml:"Cd"`
}

type xmlPacs008CdtTrfTx struct {
	PmtId          xmlPacs008PmtID         `xml:"PmtId"`
	PmtTpInf       xmlPacs008PmtTpInf      `xml:"PmtTpInf"`
	IntrBkSttlmAmt xmlActiveCurrencyAndAmt `xml:"IntrBkSttlmAmt"`
	AccptncDtTm    string                  `xml:"AccptncDtTm,omitempty"`
	ChrgBr         string                  `xml:"ChrgBr"`
	InstgAgt       xmlPacsAgent            `xml:"InstgAgt"`
	InstdAgt       xmlPacsAgent            `xml:"InstdAgt"`
	Dbtr           xmlPain001Party         `xml:"Dbtr"`
	DbtrAcct       xmlPacsAcct             `xml:"DbtrAcct"`
	Cdtr           xmlPain001Party         `xml:"Cdtr"`
	CdtrAcct       xmlPacsAcct             `xml:"CdtrAcct"`
	Purp           *xmlPacs008Purp         `xml:"Purp,omitempty"`
	RmtInf         *xmlPain001RmtInf       `xml:"RmtInf,omitempty"`
}

func isValidSettlementMethod(m string) bool {
	switch m {
	case "CLRG", "INDA", "INGA", "COVE":
		return true
	default:
		return false
	}
}

func isValidChargeBearer(cb string) bool {
	switch cb {
	case "SLEV", "SHAR", "DEBT", "CRED":
		return true
	default:
		return false
	}
}

// EncodeISO20022Pacs008 validates all UETRs, ABA routing numbers, BICs, IBANs, network value limits,
// and exact integer minor-unit control sums, and emits canonical ISO 20022 pacs.008.001.08 UTF-8 XML.
func EncodeISO20022Pacs008(msg Pacs008CreditTransfer) ([]byte, error) {
	msgID := strings.TrimSpace(msg.MessageID)
	if msgID == "" {
		return nil, fmt.Errorf("%w: pacs.008 GrpHdr.MsgId is required", ErrInvalidISO20022)
	}
	net, err := validateClearingNetwork(msg.ClearingSystem)
	if err != nil {
		return nil, err
	}
	if len(msg.Transactions) == 0 {
		return nil, fmt.Errorf("%w: pacs.008 requires at least one CdtTrfTxInf transaction", ErrInvalidISO20022)
	}
	if msg.NumberOfTransactions != 0 && msg.NumberOfTransactions != len(msg.Transactions) {
		return nil, fmt.Errorf("%w: pacs.008 NbOfTxs %d != transaction count %d",
			ErrInvalidISO20022, msg.NumberOfTransactions, len(msg.Transactions))
	}
	if msg.TotalInterbankSettleMinor < 0 {
		return nil, fmt.Errorf("%w: pacs.008 negative TotalInterbankSettleMinor %d", ErrInvalidISO20022, msg.TotalInterbankSettleMinor)
	}
	if msg.MaxTxAmountMinor < 0 {
		return nil, fmt.Errorf("%w: pacs.008 negative MaxTxAmountMinor %d", ErrInvalidISO20022, msg.MaxTxAmountMinor)
	}

	creTime := msg.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}
	sttlmDt := strings.TrimSpace(msg.InterbankSettlementDate)
	if sttlmDt == "" {
		sttlmDt = creTime.UTC().Format("2006-01-02")
	} else {
		sttlmDt, err = parseISODateStrict(sttlmDt, "IntrBkSttlmDt")
		if err != nil {
			return nil, err
		}
	}

	sttlmMtd := strings.ToUpper(strings.TrimSpace(msg.SettlementMethod))
	if sttlmMtd == "" {
		sttlmMtd = "CLRG"
	}
	if !isValidSettlementMethod(sttlmMtd) {
		return nil, fmt.Errorf("%w: unsupported SttlmMtd %q", ErrInvalidISO20022, sttlmMtd)
	}

	hdrCur := strings.ToUpper(strings.TrimSpace(msg.Currency))
	if hdrCur == "" {
		hdrCur = strings.ToUpper(strings.TrimSpace(msg.Transactions[0].Currency))
	}
	if _, err := CurrencyScale(hdrCur); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidISO20022, err)
	}

	limitMinor := effectiveLimitMinor(net, msg.MaxTxAmountMinor)
	seenUETR := make(map[string]struct{}, len(msg.Transactions))
	xmlTxs := make([]xmlPacs008CdtTrfTx, 0, len(msg.Transactions))
	var totalMinor int64

	for i, tx := range msg.Transactions {
		if err := ValidateUETR(tx.UETR); err != nil {
			return nil, fmt.Errorf("%w: tx[%d]: %w", ErrInvalidISO20022, i, err)
		}
		if _, dup := seenUETR[tx.UETR]; dup {
			return nil, fmt.Errorf("%w: duplicate UETR %s in pacs.008", ErrInvalidISO20022, tx.UETR)
		}
		seenUETR[tx.UETR] = struct{}{}

		e2e := strings.TrimSpace(tx.EndToEndID)
		if e2e == "" {
			return nil, fmt.Errorf("%w: tx[%d] EndToEndId is required", ErrInvalidISO20022, i)
		}
		txCur := strings.ToUpper(strings.TrimSpace(tx.Currency))
		if txCur == "" {
			txCur = hdrCur
		}
		if txCur != hdrCur {
			return nil, fmt.Errorf("%w: tx[%d] currency %s != header currency %s", ErrInvalidISO20022, i, txCur, hdrCur)
		}
		if tx.AmountMinor <= 0 {
			return nil, fmt.Errorf("%w: tx[%d] IntrBkSttlmAmt (%d) must be > 0", ErrInvalidISO20022, i, tx.AmountMinor)
		}
		if tx.AmountMinor > limitMinor {
			return nil, fmt.Errorf("%w: %w: tx[%d] amount %d exceeds %s limit %d",
				ErrInvalidISO20022, ErrInstantAmountLimitExceeded, i, tx.AmountMinor, net, limitMinor)
		}

		nextTot, ok := safeAddInt64(totalMinor, tx.AmountMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		totalMinor = nextTot

		svcLvl := strings.ToUpper(strings.TrimSpace(tx.ServiceLevelCode))
		if svcLvl == "" {
			svcLvl = "SDVA"
		}
		lclInstrm := strings.ToUpper(strings.TrimSpace(tx.LocalInstrumentPrtry))
		if lclInstrm == "" {
			lclInstrm = "INST"
		}
		chrgBr := strings.ToUpper(strings.TrimSpace(tx.ChargeBearer))
		if chrgBr == "" {
			chrgBr = "SLEV"
		}
		if !isValidChargeBearer(chrgBr) {
			return nil, fmt.Errorf("%w: tx[%d] invalid ChrgBr %q", ErrInvalidISO20022, i, chrgBr)
		}

		instg, err := normalizeAndValidatePacsAgent(tx.InstructingAgent, fmt.Sprintf("tx[%d].InstgAgt", i))
		if err != nil {
			return nil, err
		}
		instd, err := normalizeAndValidatePacsAgent(tx.InstructedAgent, fmt.Sprintf("tx[%d].InstdAgt", i))
		if err != nil {
			return nil, err
		}

		dbtrNm := strings.TrimSpace(tx.DebtorName)
		cdtrNm := strings.TrimSpace(tx.CreditorName)
		if dbtrNm == "" || cdtrNm == "" {
			return nil, fmt.Errorf("%w: tx[%d] Dbtr.Nm and Cdtr.Nm are required", ErrInvalidISO20022, i)
		}
		dbtrIBAN, dbtrOthr, err := validateAccountChoice(tx.DebtorIBAN, tx.DebtorAccountOther, fmt.Sprintf("tx[%d].DbtrAcct", i))
		if err != nil {
			return nil, err
		}
		cdtrIBAN, cdtrOthr, err := validateAccountChoice(tx.CreditorIBAN, tx.CreditorAccountOther, fmt.Sprintf("tx[%d].CdtrAcct", i))
		if err != nil {
			return nil, err
		}

		amtStr, err := FormatMinorAmount(tx.AmountMinor, txCur)
		if err != nil {
			return nil, err
		}
		var accDtStr string
		if !tx.AcceptanceDateTime.IsZero() {
			accDtStr = formatRFC3339UTC(tx.AcceptanceDateTime)
		}
		var purp *xmlPacs008Purp
		if p := strings.TrimSpace(tx.PurposeCode); p != "" {
			purp = &xmlPacs008Purp{Cd: p}
		}
		var rmt *xmlPain001RmtInf
		if u := strings.TrimSpace(tx.RemittanceUstrd); u != "" {
			rmt = &xmlPain001RmtInf{Ustrd: u}
		}

		xmlTxs = append(xmlTxs, xmlPacs008CdtTrfTx{
			PmtId: xmlPacs008PmtID{
				InstrId:    strings.TrimSpace(tx.InstructionID),
				EndToEndId: e2e,
				UETR:       tx.UETR,
			},
			PmtTpInf: xmlPacs008PmtTpInf{
				SvcLvl:    xmlPacs008SvcLvl{Cd: svcLvl},
				LclInstrm: xmlPacs008LclInstrm{Prtry: lclInstrm},
			},
			IntrBkSttlmAmt: xmlActiveCurrencyAndAmt{
				Ccy:   txCur,
				Value: amtStr,
			},
			AccptncDtTm: accDtStr,
			ChrgBr:      chrgBr,
			InstgAgt:    toXMLPacsAgent(instg),
			InstdAgt:    toXMLPacsAgent(instd),
			Dbtr:        xmlPain001Party{Nm: dbtrNm},
			DbtrAcct:    toXMLPacsAcct(dbtrIBAN, dbtrOthr),
			Cdtr:        xmlPain001Party{Nm: cdtrNm},
			CdtrAcct:    toXMLPacsAcct(cdtrIBAN, cdtrOthr),
			Purp:        purp,
			RmtInf:      rmt,
		})
	}

	if msg.TotalInterbankSettleMinor > 0 && msg.TotalInterbankSettleMinor != totalMinor {
		return nil, fmt.Errorf("%w: pacs.008 TtlIntrBkSttlmAmt %d != computed sum %d",
			ErrInvalidISO20022, msg.TotalInterbankSettleMinor, totalMinor)
	}
	totStr, err := FormatMinorAmount(totalMinor, hdrCur)
	if err != nil {
		return nil, err
	}

	doc := xmlPacs008Document{
		Xmlns: ISO20022Pacs008Namespace,
		FIToFICstmrCdtTrf: xmlPacs008Root{
			GrpHdr: xmlPacs008GrpHdr{
				MsgId:   msgID,
				CreDtTm: formatRFC3339UTC(creTime),
				NbOfTxs: strconv.Itoa(len(xmlTxs)),
				TtlIntrBkSttlmAmt: xmlActiveCurrencyAndAmt{
					Ccy:   hdrCur,
					Value: totStr,
				},
				IntrBkSttlmDt: sttlmDt,
				SttlmInf: xmlPacsSttlmInf{
					SttlmMtd: sttlmMtd,
					ClrSys:   &xmlClrSysID{Cd: string(net)},
				},
			},
			CdtTrfTxInf: xmlTxs,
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

// ParseISO20022Pacs008 parses and strictly validates an ISO 20022 pacs.008.001.08 XML message
// using default FedNow ($1M) or RTP ($10M) network per-transaction value limits.
func ParseISO20022Pacs008(xmlData []byte) (*Pacs008CreditTransfer, error) {
	return ParseISO20022Pacs008WithLimit(xmlData, 0)
}

// ParseISO20022Pacs008WithLimit parses and strictly validates an ISO 20022 pacs.008.001.08 XML message,
// applying maxTxAmountMinor when > 0 (e.g. $10M FedNow corporate profile) or default network limits when 0.
func ParseISO20022Pacs008WithLimit(xmlData []byte, maxTxAmountMinor int64) (*Pacs008CreditTransfer, error) {
	var doc xmlPacs008Document
	if err := xml.Unmarshal(xmlData, &doc); err != nil {
		return nil, fmt.Errorf("%w: pacs.008 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Local != "Document" || doc.XMLName.Space != ISO20022Pacs008Namespace {
		return nil, fmt.Errorf("%w: unexpected pacs.008 namespace %q (expected %q)",
			ErrInvalidISO20022, doc.XMLName.Space, ISO20022Pacs008Namespace)
	}

	hdr := doc.FIToFICstmrCdtTrf.GrpHdr
	msgID := strings.TrimSpace(hdr.MsgId)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing GrpHdr.MsgId", ErrInvalidISO20022)
	}
	creDt, err := parseRFC3339Strict(hdr.CreDtTm, "GrpHdr.CreDtTm")
	if err != nil {
		return nil, err
	}
	hdrCount, err := parseStrictPositiveCount(hdr.NbOfTxs, "GrpHdr.NbOfTxs")
	if err != nil {
		return nil, err
	}
	rawTxs := doc.FIToFICstmrCdtTrf.CdtTrfTxInf
	if len(rawTxs) != hdrCount {
		return nil, fmt.Errorf("%w: GrpHdr.NbOfTxs (%d) != actual CdtTrfTxInf count (%d)",
			ErrInvalidISO20022, hdrCount, len(rawTxs))
	}

	hdrCur := strings.ToUpper(strings.TrimSpace(hdr.TtlIntrBkSttlmAmt.Ccy))
	if _, err := CurrencyScale(hdrCur); err != nil {
		return nil, fmt.Errorf("%w: GrpHdr.TtlIntrBkSttlmAmt.Ccy: %w", ErrInvalidISO20022, err)
	}
	hdrTotalMinor, err := parsePositiveISO20022Amount(hdr.TtlIntrBkSttlmAmt.Value, hdrCur, "GrpHdr.TtlIntrBkSttlmAmt")
	if err != nil {
		return nil, err
	}
	sttlmDt, err := parseISODateStrict(hdr.IntrBkSttlmDt, "GrpHdr.IntrBkSttlmDt")
	if err != nil {
		return nil, err
	}
	sttlmMtd := strings.ToUpper(strings.TrimSpace(hdr.SttlmInf.SttlmMtd))
	if !isValidSettlementMethod(sttlmMtd) {
		return nil, fmt.Errorf("%w: invalid GrpHdr.SttlmInf.SttlmMtd %q", ErrInvalidISO20022, hdr.SttlmInf.SttlmMtd)
	}
	var clrCd string
	if hdr.SttlmInf.ClrSys != nil {
		clrCd = hdr.SttlmInf.ClrSys.Cd
	}
	net, err := validateClearingNetwork(InstantClearingNetwork(clrCd))
	if err != nil {
		return nil, err
	}

	limitMinor := effectiveLimitMinor(net, maxTxAmountMinor)
	seenUETR := make(map[string]struct{}, len(rawTxs))
	txs := make([]Pacs008TxInfo, 0, len(rawTxs))
	var sumMinor int64

	for i, rtx := range rawTxs {
		uetr := strings.TrimSpace(rtx.PmtId.UETR)
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: CdtTrfTxInf[%d]: %w", ErrInvalidISO20022, i, err)
		}
		if _, dup := seenUETR[uetr]; dup {
			return nil, fmt.Errorf("%w: duplicate UETR %s in CdtTrfTxInf[%d]", ErrInvalidISO20022, uetr, i)
		}
		seenUETR[uetr] = struct{}{}

		e2e := strings.TrimSpace(rtx.PmtId.EndToEndId)
		if e2e == "" {
			return nil, fmt.Errorf("%w: CdtTrfTxInf[%d] missing EndToEndId", ErrInvalidISO20022, i)
		}
		txCur := strings.ToUpper(strings.TrimSpace(rtx.IntrBkSttlmAmt.Ccy))
		if txCur != hdrCur {
			return nil, fmt.Errorf("%w: CdtTrfTxInf[%d] currency %s != header currency %s",
				ErrInvalidISO20022, i, txCur, hdrCur)
		}
		amtMinor, err := parsePositiveISO20022Amount(rtx.IntrBkSttlmAmt.Value, txCur, fmt.Sprintf("CdtTrfTxInf[%d].IntrBkSttlmAmt", i))
		if err != nil {
			return nil, err
		}
		if amtMinor > limitMinor {
			return nil, fmt.Errorf("%w: %w: CdtTrfTxInf[%d] amount %d exceeds %s limit %d",
				ErrInvalidISO20022, ErrInstantAmountLimitExceeded, i, amtMinor, net, limitMinor)
		}
		nextSum, ok := safeAddInt64(sumMinor, amtMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		sumMinor = nextSum

		var accDt time.Time
		if strings.TrimSpace(rtx.AccptncDtTm) != "" {
			accDt, err = parseRFC3339Strict(rtx.AccptncDtTm, fmt.Sprintf("CdtTrfTxInf[%d].AccptncDtTm", i))
			if err != nil {
				return nil, err
			}
		}

		chrgBr := strings.ToUpper(strings.TrimSpace(rtx.ChrgBr))
		if !isValidChargeBearer(chrgBr) {
			return nil, fmt.Errorf("%w: CdtTrfTxInf[%d] invalid ChrgBr %q", ErrInvalidISO20022, i, rtx.ChrgBr)
		}
		instg, err := fromXMLPacsAgent(rtx.InstgAgt, fmt.Sprintf("CdtTrfTxInf[%d].InstgAgt", i))
		if err != nil {
			return nil, err
		}
		instd, err := fromXMLPacsAgent(rtx.InstdAgt, fmt.Sprintf("CdtTrfTxInf[%d].InstdAgt", i))
		if err != nil {
			return nil, err
		}

		dbtrNm := strings.TrimSpace(rtx.Dbtr.Nm)
		cdtrNm := strings.TrimSpace(rtx.Cdtr.Nm)
		if dbtrNm == "" || cdtrNm == "" {
			return nil, fmt.Errorf("%w: CdtTrfTxInf[%d] Dbtr.Nm and Cdtr.Nm are required", ErrInvalidISO20022, i)
		}
		dbtrIBAN, dbtrOthr, err := fromXMLPacsAcct(rtx.DbtrAcct, fmt.Sprintf("CdtTrfTxInf[%d].DbtrAcct", i))
		if err != nil {
			return nil, err
		}
		cdtrIBAN, cdtrOthr, err := fromXMLPacsAcct(rtx.CdtrAcct, fmt.Sprintf("CdtTrfTxInf[%d].CdtrAcct", i))
		if err != nil {
			return nil, err
		}

		var purpCd, rmtUstrd string
		if rtx.Purp != nil {
			purpCd = strings.TrimSpace(rtx.Purp.Cd)
		}
		if rtx.RmtInf != nil {
			rmtUstrd = strings.TrimSpace(rtx.RmtInf.Ustrd)
		}

		txs = append(txs, Pacs008TxInfo{
			InstructionID:        strings.TrimSpace(rtx.PmtId.InstrId),
			EndToEndID:           e2e,
			UETR:                 uetr,
			ServiceLevelCode:     strings.TrimSpace(rtx.PmtTpInf.SvcLvl.Cd),
			LocalInstrumentPrtry: strings.TrimSpace(rtx.PmtTpInf.LclInstrm.Prtry),
			Currency:             txCur,
			AmountMinor:          amtMinor,
			AcceptanceDateTime:   accDt,
			ChargeBearer:         chrgBr,
			InstructingAgent:     instg,
			InstructedAgent:      instd,
			DebtorName:           dbtrNm,
			DebtorIBAN:           dbtrIBAN,
			DebtorAccountOther:   dbtrOthr,
			CreditorName:         cdtrNm,
			CreditorIBAN:         cdtrIBAN,
			CreditorAccountOther: cdtrOthr,
			PurposeCode:          purpCd,
			RemittanceUstrd:      rmtUstrd,
		})
	}

	if sumMinor != hdrTotalMinor {
		return nil, fmt.Errorf("%w: pacs.008 control sum mismatch: GrpHdr.TtlIntrBkSttlmAmt (%d) != sum of CdtTrfTxInf (%d)",
			ErrInvalidISO20022, hdrTotalMinor, sumMinor)
	}

	return &Pacs008CreditTransfer{
		MessageID:                 msgID,
		CreationDateTime:          creDt,
		NumberOfTransactions:      hdrCount,
		TotalInterbankSettleMinor: hdrTotalMinor,
		Currency:                  hdrCur,
		InterbankSettlementDate:   sttlmDt,
		SettlementMethod:          sttlmMtd,
		ClearingSystem:            net,
		MaxTxAmountMinor:          maxTxAmountMinor,
		Transactions:              txs,
	}, nil
}

// ============================================================================
// 5. pacs.002.001.10 — FIToFIPaymentStatusReport (Finality / Rejection Callback)
// ============================================================================

// Pacs002TxStatus represents one TxInfAndSts element inside an ISO 20022 pacs.002.001.10 message.
type Pacs002TxStatus struct {
	StatusID                string    `json:"status_id,omitempty"`
	OriginalInstructionID   string    `json:"original_instruction_id,omitempty"`
	OriginalEndToEndID      string    `json:"original_end_to_end_id"`
	OriginalUETR            string    `json:"original_uetr"`
	TransactionStatus       string    `json:"transaction_status"`       // ACCP, ACSC, ACCC, PDNG, RJCT
	ReasonCode              string    `json:"reason_code,omitempty"`    // AC01, AC04, AM04, AM02, AG01, AB05, RR04
	AdditionalInfo          string    `json:"additional_info,omitempty"`
	AcceptanceDateTime      time.Time `json:"acceptance_date_time,omitempty"`
	EffectiveSettlementDate string    `json:"effective_settlement_date,omitempty"` // YYYY-MM-DD
}

// Pacs002StatusReport represents an ISO 20022 pacs.002.001.10 FIToFIPaymentStatusReport message.
type Pacs002StatusReport struct {
	MessageID           string            `json:"message_id"`
	CreationDateTime    time.Time         `json:"creation_date_time"`
	InstructingAgent    PacsAgent         `json:"instructing_agent"`
	InstructedAgent     PacsAgent         `json:"instructed_agent"`
	OriginalMessageID   string            `json:"original_message_id"`
	OriginalMessageName string            `json:"original_message_name,omitempty"` // defaults to "pacs.008.001.08"
	GroupStatus         string            `json:"group_status,omitempty"`
	Transactions        []Pacs002TxStatus `json:"transactions"`
}

type xmlPacs002Document struct {
	XMLName        xml.Name       `xml:"Document"`
	Xmlns          string         `xml:"xmlns,attr"`
	FIToFIPmtStsRpt xmlPacs002Root `xml:"FIToFIPmtStsRpt"`
}

type xmlPacs002Root struct {
	GrpHdr            xmlPacs002GrpHdr       `xml:"GrpHdr"`
	OrgnlGrpInfAndSts xmlPacs002OrgnlGrp     `xml:"OrgnlGrpInfAndSts"`
	TxInfAndSts       []xmlPacs002TxInfSts   `xml:"TxInfAndSts"`
}

type xmlPacs002GrpHdr struct {
	MsgId    string       `xml:"MsgId"`
	CreDtTm  string       `xml:"CreDtTm"`
	InstgAgt xmlPacsAgent `xml:"InstgAgt"`
	InstdAgt xmlPacsAgent `xml:"InstdAgt"`
}

type xmlPacs002OrgnlGrp struct {
	OrgnlMsgId   string `xml:"OrgnlMsgId"`
	OrgnlMsgNmId string `xml:"OrgnlMsgNmId"`
	GrpSts       string `xml:"GrpSts,omitempty"`
}

type xmlPacsRsn struct {
	Cd    string `xml:"Cd,omitempty"`
	Prtry string `xml:"Prtry,omitempty"`
}

type xmlPacsStsRsnInf struct {
	Rsn      xmlPacsRsn `xml:"Rsn"`
	AddtlInf string     `xml:"AddtlInf,omitempty"`
}

type xmlPacsDateChoice struct {
	Dt string `xml:"Dt"`
}

type xmlPacs002TxInfSts struct {
	StsId              string             `xml:"StsId,omitempty"`
	OrgnlInstrId       string             `xml:"OrgnlInstrId,omitempty"`
	OrgnlEndToEndId    string             `xml:"OrgnlEndToEndId"`
	OrgnlUETR          string             `xml:"OrgnlUETR"`
	TxSts              string             `xml:"TxSts"`
	StsRsnInf          *xmlPacsStsRsnInf  `xml:"StsRsnInf,omitempty"`
	AccptncDtTm        string             `xml:"AccptncDtTm,omitempty"`
	FctvIntrBkSttlmDt  *xmlPacsDateChoice `xml:"FctvIntrBkSttlmDt,omitempty"`
	EffectiveSttlmDt   string             `xml:"EffectiveSttlmDt,omitempty"`
}

func isValidInstantTxStatus(sts string) bool {
	switch sts {
	case InstantStatusAcceptedTech, InstantStatusSettled, InstantStatusAcceptedCustomer,
		InstantStatusPending, InstantStatusRejected:
		return true
	default:
		return false
	}
}

func isValidInstantGroupStatus(sts string) bool {
	if sts == InstantStatusPartiallyAccept {
		return true
	}
	return isValidInstantTxStatus(sts)
}

// EncodeISO20022Pacs002 validates agents, UETRs, status codes, and rejection reasons,
// and emits canonical ISO 20022 pacs.002.001.10 UTF-8 XML.
func EncodeISO20022Pacs002(rep Pacs002StatusReport) ([]byte, error) {
	msgID := strings.TrimSpace(rep.MessageID)
	origMsgID := strings.TrimSpace(rep.OriginalMessageID)
	if msgID == "" || origMsgID == "" {
		return nil, fmt.Errorf("%w: pacs.002 MsgId and OrgnlMsgId are required", ErrInvalidISO20022)
	}
	if len(rep.Transactions) == 0 {
		return nil, fmt.Errorf("%w: pacs.002 requires at least one TxInfAndSts element", ErrInvalidISO20022)
	}
	instg, err := normalizeAndValidatePacsAgent(rep.InstructingAgent, "pacs.002.GrpHdr.InstgAgt")
	if err != nil {
		return nil, err
	}
	instd, err := normalizeAndValidatePacsAgent(rep.InstructedAgent, "pacs.002.GrpHdr.InstdAgt")
	if err != nil {
		return nil, err
	}

	creTime := rep.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}
	origNm := strings.TrimSpace(rep.OriginalMessageName)
	if origNm == "" {
		origNm = "pacs.008.001.08"
	}
	grpSts := strings.ToUpper(strings.TrimSpace(rep.GroupStatus))
	if grpSts != "" && !isValidInstantGroupStatus(grpSts) {
		return nil, fmt.Errorf("%w: invalid pacs.002 GrpSts %q", ErrInvalidISO20022, rep.GroupStatus)
	}

	xmlTxs := make([]xmlPacs002TxInfSts, 0, len(rep.Transactions))
	for i, tx := range rep.Transactions {
		if err := ValidateUETR(tx.OriginalUETR); err != nil {
			return nil, fmt.Errorf("%w: pacs.002 TxInfAndSts[%d]: %w", ErrInvalidISO20022, i, err)
		}
		origE2E := strings.TrimSpace(tx.OriginalEndToEndID)
		if origE2E == "" {
			return nil, fmt.Errorf("%w: pacs.002 TxInfAndSts[%d] OrgnlEndToEndId is required", ErrInvalidISO20022, i)
		}
		sts := strings.ToUpper(strings.TrimSpace(tx.TransactionStatus))
		if !isValidInstantTxStatus(sts) {
			return nil, fmt.Errorf("%w: pacs.002 TxInfAndSts[%d] invalid TxSts %q", ErrInvalidISO20022, i, tx.TransactionStatus)
		}
		rsnCd := strings.ToUpper(strings.TrimSpace(tx.ReasonCode))
		addtl := strings.TrimSpace(tx.AdditionalInfo)
		if sts == InstantStatusRejected && rsnCd == "" {
			return nil, fmt.Errorf("%w: pacs.002 TxInfAndSts[%d] RJCT requires ReasonCode", ErrInvalidISO20022, i)
		}

		var rsnBlock *xmlPacsStsRsnInf
		if rsnCd != "" || addtl != "" {
			rsnBlock = &xmlPacsStsRsnInf{
				Rsn:      xmlPacsRsn{Cd: rsnCd},
				AddtlInf: addtl,
			}
		}
		var accStr string
		if !tx.AcceptanceDateTime.IsZero() {
			accStr = formatRFC3339UTC(tx.AcceptanceDateTime)
		}
		var fctv *xmlPacsDateChoice
		if strings.TrimSpace(tx.EffectiveSettlementDate) != "" {
			dt, err := parseISODateStrict(tx.EffectiveSettlementDate, fmt.Sprintf("TxInfAndSts[%d].EffectiveSettlementDate", i))
			if err != nil {
				return nil, err
			}
			fctv = &xmlPacsDateChoice{Dt: dt}
		}

		xmlTxs = append(xmlTxs, xmlPacs002TxInfSts{
			StsId:             strings.TrimSpace(tx.StatusID),
			OrgnlInstrId:      strings.TrimSpace(tx.OriginalInstructionID),
			OrgnlEndToEndId:   origE2E,
			OrgnlUETR:         tx.OriginalUETR,
			TxSts:             sts,
			StsRsnInf:         rsnBlock,
			AccptncDtTm:       accStr,
			FctvIntrBkSttlmDt: fctv,
		})
	}

	doc := xmlPacs002Document{
		Xmlns: ISO20022Pacs002Namespace,
		FIToFIPmtStsRpt: xmlPacs002Root{
			GrpHdr: xmlPacs002GrpHdr{
				MsgId:    msgID,
				CreDtTm:  formatRFC3339UTC(creTime),
				InstgAgt: toXMLPacsAgent(instg),
				InstdAgt: toXMLPacsAgent(instd),
			},
			OrgnlGrpInfAndSts: xmlPacs002OrgnlGrp{
				OrgnlMsgId:   origMsgID,
				OrgnlMsgNmId: origNm,
				GrpSts:       grpSts,
			},
			TxInfAndSts: xmlTxs,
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

// ParseISO20022Pacs002 parses and strictly validates an ISO 20022 pacs.002.001.10 XML document.
func ParseISO20022Pacs002(xmlData []byte) (*Pacs002StatusReport, error) {
	var doc xmlPacs002Document
	if err := xml.Unmarshal(xmlData, &doc); err != nil {
		return nil, fmt.Errorf("%w: pacs.002 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Local != "Document" || doc.XMLName.Space != ISO20022Pacs002Namespace {
		return nil, fmt.Errorf("%w: unexpected pacs.002 namespace %q (expected %q)",
			ErrInvalidISO20022, doc.XMLName.Space, ISO20022Pacs002Namespace)
	}

	hdr := doc.FIToFIPmtStsRpt.GrpHdr
	msgID := strings.TrimSpace(hdr.MsgId)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing pacs.002 GrpHdr.MsgId", ErrInvalidISO20022)
	}
	creDt, err := parseRFC3339Strict(hdr.CreDtTm, "pacs.002.GrpHdr.CreDtTm")
	if err != nil {
		return nil, err
	}
	instg, err := fromXMLPacsAgent(hdr.InstgAgt, "pacs.002.GrpHdr.InstgAgt")
	if err != nil {
		return nil, err
	}
	instd, err := fromXMLPacsAgent(hdr.InstdAgt, "pacs.002.GrpHdr.InstdAgt")
	if err != nil {
		return nil, err
	}

	ogrp := doc.FIToFIPmtStsRpt.OrgnlGrpInfAndSts
	origMsgID := strings.TrimSpace(ogrp.OrgnlMsgId)
	origNm := strings.TrimSpace(ogrp.OrgnlMsgNmId)
	if origMsgID == "" || origNm == "" {
		return nil, fmt.Errorf("%w: missing OrgnlMsgId or OrgnlMsgNmId in pacs.002", ErrInvalidISO20022)
	}
	grpSts := strings.ToUpper(strings.TrimSpace(ogrp.GrpSts))
	if grpSts != "" && !isValidInstantGroupStatus(grpSts) {
		return nil, fmt.Errorf("%w: invalid pacs.002 GrpSts %q", ErrInvalidISO20022, ogrp.GrpSts)
	}

	rawTxs := doc.FIToFIPmtStsRpt.TxInfAndSts
	if len(rawTxs) == 0 {
		return nil, fmt.Errorf("%w: pacs.002 contains zero TxInfAndSts items", ErrInvalidISO20022)
	}

	txs := make([]Pacs002TxStatus, 0, len(rawTxs))
	for i, rtx := range rawTxs {
		uetr := strings.TrimSpace(rtx.OrgnlUETR)
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: pacs.002 TxInfAndSts[%d]: %w", ErrInvalidISO20022, i, err)
		}
		origE2E := strings.TrimSpace(rtx.OrgnlEndToEndId)
		if origE2E == "" {
			return nil, fmt.Errorf("%w: pacs.002 TxInfAndSts[%d] missing OrgnlEndToEndId", ErrInvalidISO20022, i)
		}
		sts := strings.ToUpper(strings.TrimSpace(rtx.TxSts))
		if !isValidInstantTxStatus(sts) {
			return nil, fmt.Errorf("%w: pacs.002 TxInfAndSts[%d] invalid TxSts %q", ErrInvalidISO20022, i, rtx.TxSts)
		}
		var rsnCd, addtl string
		if rtx.StsRsnInf != nil {
			rsnCd = strings.ToUpper(strings.TrimSpace(rtx.StsRsnInf.Rsn.Cd))
			if rsnCd == "" {
				rsnCd = strings.ToUpper(strings.TrimSpace(rtx.StsRsnInf.Rsn.Prtry))
			}
			addtl = strings.TrimSpace(rtx.StsRsnInf.AddtlInf)
		}
		if sts == InstantStatusRejected && rsnCd == "" {
			return nil, fmt.Errorf("%w: pacs.002 TxInfAndSts[%d] RJCT missing StsRsnInf/Rsn/Cd", ErrInvalidISO20022, i)
		}

		var accDt time.Time
		if strings.TrimSpace(rtx.AccptncDtTm) != "" {
			accDt, err = parseRFC3339Strict(rtx.AccptncDtTm, fmt.Sprintf("TxInfAndSts[%d].AccptncDtTm", i))
			if err != nil {
				return nil, err
			}
		}

		var effDt string
		rawEff := strings.TrimSpace(rtx.EffectiveSttlmDt)
		if rtx.FctvIntrBkSttlmDt != nil && strings.TrimSpace(rtx.FctvIntrBkSttlmDt.Dt) != "" {
			rawEff = rtx.FctvIntrBkSttlmDt.Dt
		}
		if rawEff != "" {
			effDt, err = parseISODateStrict(rawEff, fmt.Sprintf("TxInfAndSts[%d].EffectiveSettlementDate", i))
			if err != nil {
				return nil, err
			}
		}

		txs = append(txs, Pacs002TxStatus{
			StatusID:                strings.TrimSpace(rtx.StsId),
			OriginalInstructionID:   strings.TrimSpace(rtx.OrgnlInstrId),
			OriginalEndToEndID:      origE2E,
			OriginalUETR:            uetr,
			TransactionStatus:       sts,
			ReasonCode:              rsnCd,
			AdditionalInfo:          addtl,
			AcceptanceDateTime:      accDt,
			EffectiveSettlementDate: effDt,
		})
	}

	return &Pacs002StatusReport{
		MessageID:           msgID,
		CreationDateTime:    creDt,
		InstructingAgent:    instg,
		InstructedAgent:     instd,
		OriginalMessageID:   origMsgID,
		OriginalMessageName: origNm,
		GroupStatus:         grpSts,
		Transactions:        txs,
	}, nil
}

// ============================================================================
// 6. pacs.004.001.09 — PaymentReturn (Post-Settlement Return / Recall)
// ============================================================================

// Pacs004OriginalGroupInfo represents an ISO 20022 OriginalGroupHeader18 / OriginalGroupInformation29 element in pacs.004.001.09.
type Pacs004OriginalGroupInfo struct {
	OriginalMessageID        string    `json:"original_message_id"`
	OriginalMessageName      string    `json:"original_message_name"` // e.g. "pacs.009.001.08", "pacs.008.001.08"
	OriginalCreationDateTime time.Time `json:"original_creation_date_time,omitempty"`
}

// Pacs004ChargeInfo represents a ChrgsInf compensation/return-deduction charge element in ISO 20022 pacs.004.001.09.
type Pacs004ChargeInfo struct {
	AmountMinor int64     `json:"amount_minor"`
	Currency    string    `json:"currency"`
	Agent       PacsAgent `json:"agent"`
}

// Pacs004ReturnTx represents one TxInf element inside an ISO 20022 pacs.004.001.09 PaymentReturn message.
type Pacs004ReturnTx struct {
	ReturnID                  string              `json:"return_id"`
	OriginalMessageID         string              `json:"original_message_id,omitempty"`
	OriginalMessageName       string              `json:"original_message_name,omitempty"` // defaults to "pacs.008.001.08"
	OriginalCreationDateTime  time.Time           `json:"original_creation_date_time,omitempty"`
	OriginalInstructionID     string              `json:"original_instruction_id,omitempty"`
	OriginalEndToEndID        string              `json:"original_end_to_end_id"`
	OriginalTxID              string              `json:"original_tx_id,omitempty"`
	OriginalUETR              string              `json:"original_uetr"`
	Currency                  string              `json:"currency"`
	OriginalInterbankAmtMinor int64               `json:"original_interbank_amt_minor,omitempty"`
	OriginalSettlementDate    string              `json:"original_settlement_date,omitempty"`
	ReturnedInterbankAmtMinor int64               `json:"returned_interbank_amt_minor"`
	ChargeBearer              string              `json:"charge_bearer,omitempty"`
	ChargesInfo               []Pacs004ChargeInfo `json:"charges_info,omitempty"`
	ReturnReasonCode          string              `json:"return_reason_code"` // e.g. "AC04", "AM04", "RR04", "FOCR", "MD06", "FRAD", "DUPL"
	AdditionalInfo            string              `json:"additional_info,omitempty"`
	InstructingAgent          PacsAgent           `json:"instructing_agent"`
	InstructedAgent           PacsAgent           `json:"instructed_agent"`
}

// Pacs004PaymentReturn represents an ISO 20022 pacs.004.001.09 PaymentReturn message.
type Pacs004PaymentReturn struct {
	MessageID                   string                    `json:"message_id"`
	CreationDateTime            time.Time                 `json:"creation_date_time"`
	NumberOfTransactions        int                       `json:"number_of_transactions,omitempty"`
	TotalReturnedInterbankMinor int64                     `json:"total_returned_interbank_minor,omitempty"`
	Currency                    string                    `json:"currency"`
	InterbankSettlementDate     string                    `json:"interbank_settlement_date"`   // YYYY-MM-DD
	SettlementMethod            string                    `json:"settlement_method,omitempty"` // defaults to "CLRG"
	ClearingSystem              InstantClearingNetwork    `json:"clearing_system"`             // "FDW", "RTP", RTGS code, or "" for bilateral INDA/INGA
	OriginalGroupInfo           *Pacs004OriginalGroupInfo `json:"original_group_info,omitempty"`
	Transactions                []Pacs004ReturnTx         `json:"transactions"`
}

type xmlPacs004Document struct {
	XMLName xml.Name       `xml:"Document"`
	Xmlns   string         `xml:"xmlns,attr"`
	PmtRtr  xmlPacs004Root `xml:"PmtRtr"`
}

type xmlPacs004Root struct {
	GrpHdr      xmlPacs004GrpHdr       `xml:"GrpHdr"`
	OrgnlGrpInf *xmlPacs004OrgnlGrpInf `xml:"OrgnlGrpInf,omitempty"`
	TxInf       []xmlPacs004TxInf      `xml:"TxInf"`
}

type xmlPacs004GrpHdr struct {
	MsgId                 string                  `xml:"MsgId"`
	CreDtTm               string                  `xml:"CreDtTm"`
	NbOfTxs               string                  `xml:"NbOfTxs"`
	TtlRtrdIntrBkSttlmAmt xmlActiveCurrencyAndAmt `xml:"TtlRtrdIntrBkSttlmAmt"`
	IntrBkSttlmDt         string                  `xml:"IntrBkSttlmDt"`
	SttlmInf              xmlPacsSttlmInf         `xml:"SttlmInf"`
}

type xmlPacs004OrgnlGrpInf struct {
	OrgnlMsgId   string `xml:"OrgnlMsgId"`
	OrgnlMsgNmId string `xml:"OrgnlMsgNmId"`
	OrgnlCreDtTm string `xml:"OrgnlCreDtTm,omitempty"`
}

type xmlPacs004ChrgsInf struct {
	Amt xmlActiveCurrencyAndAmt `xml:"Amt"`
	Agt xmlPacsAgent            `xml:"Agt"`
}

type xmlPacs004TxInf struct {
	RtrId               string                   `xml:"RtrId"`
	OrgnlGrpInf         *xmlPacs004OrgnlGrpInf   `xml:"OrgnlGrpInf,omitempty"`
	OrgnlInstrId        string                   `xml:"OrgnlInstrId,omitempty"`
	OrgnlEndToEndId     string                   `xml:"OrgnlEndToEndId"`
	OrgnlTxId           string                   `xml:"OrgnlTxId,omitempty"`
	OrgnlUETR           string                   `xml:"OrgnlUETR"`
	OrgnlIntrBkSttlmAmt *xmlActiveCurrencyAndAmt `xml:"OrgnlIntrBkSttlmAmt,omitempty"`
	OrgnlIntrBkSttlmDt  string                   `xml:"OrgnlIntrBkSttlmDt,omitempty"`
	RtrdIntrBkSttlmAmt  xmlActiveCurrencyAndAmt  `xml:"RtrdIntrBkSttlmAmt"`
	ChrgBr              string                   `xml:"ChrgBr,omitempty"`
	ChrgsInf            []xmlPacs004ChrgsInf     `xml:"ChrgsInf,omitempty"`
	RtrRsnInf           xmlPacsStsRsnInf         `xml:"RtrRsnInf"`
	InstgAgt            xmlPacsAgent             `xml:"InstgAgt"`
	InstdAgt            xmlPacsAgent             `xml:"InstdAgt"`
}

func validatePacs004ClearingSystem(raw InstantClearingNetwork, settlementMethod string) (InstantClearingNetwork, error) {
	s := strings.ToUpper(strings.TrimSpace(string(raw)))
	if s == "" {
		if settlementMethod == "CLRG" {
			return "", fmt.Errorf("%w: pacs.004 SttlmMtd CLRG requires ClearingSystem", ErrInvalidISO20022)
		}
		return "", nil
	}
	switch s {
	case string(ClearingFedNow), string(ClearingRTP),
		"TGT", "T2", "BOJ", "CLS", "CHPS", "CHIPS", "CHAP", "CHAPS", "FED", "FEDWIRE", "USABA", "EURO1", "STEP2":
		return InstantClearingNetwork(s), nil
	default:
		return "", fmt.Errorf("%w: unsupported pacs.004 clearing network %q", ErrInvalidISO20022, raw)
	}
}

// EncodeISO20022Pacs004 validates return identifiers, UETRs, agents, 0 < RtrdIntrBkSttlmAmt <= OrgnlIntrBkSttlmAmt,
// charges, and exact header control sums, and emits canonical ISO 20022 pacs.004.001.09 UTF-8 XML.
func EncodeISO20022Pacs004(ret Pacs004PaymentReturn) ([]byte, error) {
	msgID := strings.TrimSpace(ret.MessageID)
	if msgID == "" {
		return nil, fmt.Errorf("%w: pacs.004 GrpHdr.MsgId is required", ErrInvalidISO20022)
	}
	sttlmMtd := strings.ToUpper(strings.TrimSpace(ret.SettlementMethod))
	if sttlmMtd == "" {
		if strings.TrimSpace(string(ret.ClearingSystem)) == "" {
			sttlmMtd = "INDA"
		} else {
			sttlmMtd = "CLRG"
		}
	}
	if !isValidSettlementMethod(sttlmMtd) {
		return nil, fmt.Errorf("%w: invalid pacs.004 SttlmMtd %q", ErrInvalidISO20022, sttlmMtd)
	}
	net, err := validatePacs004ClearingSystem(ret.ClearingSystem, sttlmMtd)
	if err != nil {
		return nil, err
	}
	if len(ret.Transactions) == 0 {
		return nil, fmt.Errorf("%w: pacs.004 requires at least one TxInf element", ErrInvalidISO20022)
	}
	if ret.NumberOfTransactions != 0 && ret.NumberOfTransactions != len(ret.Transactions) {
		return nil, fmt.Errorf("%w: pacs.004 NbOfTxs %d != transaction count %d",
			ErrInvalidISO20022, ret.NumberOfTransactions, len(ret.Transactions))
	}
	if ret.TotalReturnedInterbankMinor < 0 {
		return nil, fmt.Errorf("%w: pacs.004 negative TotalReturnedInterbankMinor %d", ErrInvalidISO20022, ret.TotalReturnedInterbankMinor)
	}

	creTime := ret.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}
	sttlmDt := strings.TrimSpace(ret.InterbankSettlementDate)
	if sttlmDt == "" {
		sttlmDt = creTime.UTC().Format("2006-01-02")
	} else {
		sttlmDt, err = parseISODateStrict(sttlmDt, "pacs.004.IntrBkSttlmDt")
		if err != nil {
			return nil, err
		}
	}

	var rootOrigGrp *xmlPacs004OrgnlGrpInf
	if ret.OriginalGroupInfo != nil {
		omID := strings.TrimSpace(ret.OriginalGroupInfo.OriginalMessageID)
		if omID == "" {
			return nil, fmt.Errorf("%w: pacs.004 OrgnlGrpInf.OrgnlMsgId is required when OriginalGroupInfo is set", ErrInvalidISO20022)
		}
		omNm := strings.TrimSpace(ret.OriginalGroupInfo.OriginalMessageName)
		if omNm == "" {
			omNm = "pacs.009.001.08"
		}
		var omCre string
		if !ret.OriginalGroupInfo.OriginalCreationDateTime.IsZero() {
			omCre = formatRFC3339UTC(ret.OriginalGroupInfo.OriginalCreationDateTime)
		}
		rootOrigGrp = &xmlPacs004OrgnlGrpInf{
			OrgnlMsgId:   omID,
			OrgnlMsgNmId: omNm,
			OrgnlCreDtTm: omCre,
		}
	}

	hdrCur := strings.ToUpper(strings.TrimSpace(ret.Currency))
	if hdrCur == "" {
		hdrCur = strings.ToUpper(strings.TrimSpace(ret.Transactions[0].Currency))
	}
	if _, err := CurrencyScale(hdrCur); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidISO20022, err)
	}

	seenRtrID := make(map[string]struct{}, len(ret.Transactions))
	xmlTxs := make([]xmlPacs004TxInf, 0, len(ret.Transactions))
	var totalReturnedMinor int64

	for i, tx := range ret.Transactions {
		rtrID := strings.TrimSpace(tx.ReturnID)
		if rtrID == "" {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] RtrId is required", ErrInvalidISO20022, i)
		}
		if _, dup := seenRtrID[rtrID]; dup {
			return nil, fmt.Errorf("%w: duplicate RtrId %q in pacs.004", ErrInvalidISO20022, rtrID)
		}
		seenRtrID[rtrID] = struct{}{}

		if err := ValidateUETR(tx.OriginalUETR); err != nil {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d]: %w", ErrInvalidISO20022, i, err)
		}
		origE2E := strings.TrimSpace(tx.OriginalEndToEndID)
		if origE2E == "" {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] OrgnlEndToEndId is required", ErrInvalidISO20022, i)
		}
		txCur := strings.ToUpper(strings.TrimSpace(tx.Currency))
		if txCur == "" {
			txCur = hdrCur
		}
		if txCur != hdrCur {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] currency %s != header currency %s", ErrInvalidISO20022, i, txCur, hdrCur)
		}
		if tx.ReturnedInterbankAmtMinor <= 0 {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] RtrdIntrBkSttlmAmt (%d) must be > 0",
				ErrInvalidISO20022, i, tx.ReturnedInterbankAmtMinor)
		}
		if tx.OriginalInterbankAmtMinor < 0 {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] negative OrgnlIntrBkSttlmAmt (%d)",
				ErrInvalidISO20022, i, tx.OriginalInterbankAmtMinor)
		}
		if tx.OriginalInterbankAmtMinor > 0 && tx.ReturnedInterbankAmtMinor > tx.OriginalInterbankAmtMinor {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] RtrdIntrBkSttlmAmt (%d) exceeds OrgnlIntrBkSttlmAmt (%d)",
				ErrInvalidISO20022, i, tx.ReturnedInterbankAmtMinor, tx.OriginalInterbankAmtMinor)
		}

		var origSttlmDt string
		if strings.TrimSpace(tx.OriginalSettlementDate) != "" {
			origSttlmDt, err = parseISODateStrict(tx.OriginalSettlementDate, fmt.Sprintf("pacs.004.TxInf[%d].OrgnlIntrBkSttlmDt", i))
			if err != nil {
				return nil, err
			}
		}

		chrgBr := strings.ToUpper(strings.TrimSpace(tx.ChargeBearer))
		if chrgBr != "" && !isValidChargeBearer(chrgBr) {
			return nil, fmt.Errorf("%w: invalid pacs.004 TxInf[%d] ChrgBr %q", ErrInvalidISO20022, i, tx.ChargeBearer)
		}

		var xmlCharges []xmlPacs004ChrgsInf
		for cIdx, ch := range tx.ChargesInfo {
			if ch.AmountMinor <= 0 {
				return nil, fmt.Errorf("%w: pacs.004 TxInf[%d].ChrgsInf[%d] amount (%d) must be > 0",
					ErrInvalidISO20022, i, cIdx, ch.AmountMinor)
			}
			chCur := strings.ToUpper(strings.TrimSpace(ch.Currency))
			if chCur == "" {
				chCur = txCur
			}
			if _, err := CurrencyScale(chCur); err != nil {
				return nil, fmt.Errorf("%w: pacs.004 TxInf[%d].ChrgsInf[%d]: %w", ErrInvalidISO20022, i, cIdx, err)
			}
			chStr, err := FormatMinorAmount(ch.AmountMinor, chCur)
			if err != nil {
				return nil, err
			}
			chAgt, err := normalizeAndValidatePacsAgent(ch.Agent, fmt.Sprintf("pacs.004.TxInf[%d].ChrgsInf[%d].Agt", i, cIdx))
			if err != nil {
				return nil, err
			}
			xmlCharges = append(xmlCharges, xmlPacs004ChrgsInf{
				Amt: xmlActiveCurrencyAndAmt{Ccy: chCur, Value: chStr},
				Agt: toXMLPacsAgent(chAgt),
			})
		}

		rsnCd := strings.ToUpper(strings.TrimSpace(tx.ReturnReasonCode))
		if rsnCd == "" {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] RtrRsnInf/Rsn/Cd is required", ErrInvalidISO20022, i)
		}
		instg, err := normalizeAndValidatePacsAgent(tx.InstructingAgent, fmt.Sprintf("pacs.004.TxInf[%d].InstgAgt", i))
		if err != nil {
			return nil, err
		}
		instd, err := normalizeAndValidatePacsAgent(tx.InstructedAgent, fmt.Sprintf("pacs.004.TxInf[%d].InstdAgt", i))
		if err != nil {
			return nil, err
		}

		nextTot, ok := safeAddInt64(totalReturnedMinor, tx.ReturnedInterbankAmtMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		totalReturnedMinor = nextTot

		var origGrp *xmlPacs004OrgnlGrpInf
		if strings.TrimSpace(tx.OriginalMessageID) != "" {
			nm := strings.TrimSpace(tx.OriginalMessageName)
			if nm == "" {
				nm = "pacs.008.001.08"
			}
			var oCre string
			if !tx.OriginalCreationDateTime.IsZero() {
				oCre = formatRFC3339UTC(tx.OriginalCreationDateTime)
			}
			origGrp = &xmlPacs004OrgnlGrpInf{
				OrgnlMsgId:   strings.TrimSpace(tx.OriginalMessageID),
				OrgnlMsgNmId: nm,
				OrgnlCreDtTm: oCre,
			}
		}

		var origAmt *xmlActiveCurrencyAndAmt
		if tx.OriginalInterbankAmtMinor > 0 {
			origStr, err := FormatMinorAmount(tx.OriginalInterbankAmtMinor, txCur)
			if err != nil {
				return nil, err
			}
			origAmt = &xmlActiveCurrencyAndAmt{
				Ccy:   txCur,
				Value: origStr,
			}
		}
		rtrStr, err := FormatMinorAmount(tx.ReturnedInterbankAmtMinor, txCur)
		if err != nil {
			return nil, err
		}

		xmlTxs = append(xmlTxs, xmlPacs004TxInf{
			RtrId:               rtrID,
			OrgnlGrpInf:         origGrp,
			OrgnlInstrId:        strings.TrimSpace(tx.OriginalInstructionID),
			OrgnlEndToEndId:     origE2E,
			OrgnlTxId:           strings.TrimSpace(tx.OriginalTxID),
			OrgnlUETR:           tx.OriginalUETR,
			OrgnlIntrBkSttlmAmt: origAmt,
			OrgnlIntrBkSttlmDt:  origSttlmDt,
			RtrdIntrBkSttlmAmt: xmlActiveCurrencyAndAmt{
				Ccy:   txCur,
				Value: rtrStr,
			},
			ChrgBr:   chrgBr,
			ChrgsInf: xmlCharges,
			RtrRsnInf: xmlPacsStsRsnInf{
				Rsn:      xmlPacsRsn{Cd: rsnCd},
				AddtlInf: strings.TrimSpace(tx.AdditionalInfo),
			},
			InstgAgt: toXMLPacsAgent(instg),
			InstdAgt: toXMLPacsAgent(instd),
		})
	}

	if ret.TotalReturnedInterbankMinor > 0 && ret.TotalReturnedInterbankMinor != totalReturnedMinor {
		return nil, fmt.Errorf("%w: pacs.004 TtlRtrdIntrBkSttlmAmt %d != computed sum %d",
			ErrInvalidISO20022, ret.TotalReturnedInterbankMinor, totalReturnedMinor)
	}
	totStr, err := FormatMinorAmount(totalReturnedMinor, hdrCur)
	if err != nil {
		return nil, err
	}

	var xmlClrSys *xmlClrSysID
	if net != "" {
		xmlClrSys = &xmlClrSysID{Cd: string(net)}
	}

	doc := xmlPacs004Document{
		Xmlns: ISO20022Pacs004Namespace,
		PmtRtr: xmlPacs004Root{
			GrpHdr: xmlPacs004GrpHdr{
				MsgId:   msgID,
				CreDtTm: formatRFC3339UTC(creTime),
				NbOfTxs: strconv.Itoa(len(xmlTxs)),
				TtlRtrdIntrBkSttlmAmt: xmlActiveCurrencyAndAmt{
					Ccy:   hdrCur,
					Value: totStr,
				},
				IntrBkSttlmDt: sttlmDt,
				SttlmInf: xmlPacsSttlmInf{
					SttlmMtd: sttlmMtd,
					ClrSys:   xmlClrSys,
				},
			},
			OrgnlGrpInf: rootOrigGrp,
			TxInf:       xmlTxs,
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

// ParseISO20022Pacs004 parses and strictly validates an ISO 20022 pacs.004.001.09 PaymentReturn XML document,
// verifying UETRs, ABA/BIC agents, charges, 0 < RtrdIntrBkSttlmAmt <= OrgnlIntrBkSttlmAmt, and exact header control sum.
func ParseISO20022Pacs004(xmlData []byte) (*Pacs004PaymentReturn, error) {
	var doc xmlPacs004Document
	if err := xml.Unmarshal(xmlData, &doc); err != nil {
		return nil, fmt.Errorf("%w: pacs.004 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Local != "Document" || doc.XMLName.Space != ISO20022Pacs004Namespace {
		return nil, fmt.Errorf("%w: unexpected pacs.004 namespace %q (expected %q)",
			ErrInvalidISO20022, doc.XMLName.Space, ISO20022Pacs004Namespace)
	}

	hdr := doc.PmtRtr.GrpHdr
	msgID := strings.TrimSpace(hdr.MsgId)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing pacs.004 GrpHdr.MsgId", ErrInvalidISO20022)
	}
	creDt, err := parseRFC3339Strict(hdr.CreDtTm, "pacs.004.GrpHdr.CreDtTm")
	if err != nil {
		return nil, err
	}
	hdrCount, err := parseStrictPositiveCount(hdr.NbOfTxs, "pacs.004.GrpHdr.NbOfTxs")
	if err != nil {
		return nil, err
	}
	rawTxs := doc.PmtRtr.TxInf
	if len(rawTxs) != hdrCount {
		return nil, fmt.Errorf("%w: pacs.004 GrpHdr.NbOfTxs (%d) != actual TxInf count (%d)",
			ErrInvalidISO20022, hdrCount, len(rawTxs))
	}

	hdrCur := strings.ToUpper(strings.TrimSpace(hdr.TtlRtrdIntrBkSttlmAmt.Ccy))
	if _, err := CurrencyScale(hdrCur); err != nil {
		return nil, fmt.Errorf("%w: pacs.004 GrpHdr.TtlRtrdIntrBkSttlmAmt.Ccy: %w", ErrInvalidISO20022, err)
	}
	hdrTotalMinor, err := parsePositiveISO20022Amount(hdr.TtlRtrdIntrBkSttlmAmt.Value, hdrCur, "pacs.004.GrpHdr.TtlRtrdIntrBkSttlmAmt")
	if err != nil {
		return nil, err
	}
	sttlmDt, err := parseISODateStrict(hdr.IntrBkSttlmDt, "pacs.004.GrpHdr.IntrBkSttlmDt")
	if err != nil {
		return nil, err
	}
	sttlmMtd := strings.ToUpper(strings.TrimSpace(hdr.SttlmInf.SttlmMtd))
	if !isValidSettlementMethod(sttlmMtd) {
		return nil, fmt.Errorf("%w: invalid pacs.004 SttlmMtd %q", ErrInvalidISO20022, hdr.SttlmInf.SttlmMtd)
	}
	var clrCd string
	if hdr.SttlmInf.ClrSys != nil {
		clrCd = hdr.SttlmInf.ClrSys.Cd
	}
	net, err := validatePacs004ClearingSystem(InstantClearingNetwork(clrCd), sttlmMtd)
	if err != nil {
		return nil, err
	}

	var rootOrigGrp *Pacs004OriginalGroupInfo
	if doc.PmtRtr.OrgnlGrpInf != nil {
		omID := strings.TrimSpace(doc.PmtRtr.OrgnlGrpInf.OrgnlMsgId)
		omNm := strings.TrimSpace(doc.PmtRtr.OrgnlGrpInf.OrgnlMsgNmId)
		if omID == "" {
			return nil, fmt.Errorf("%w: pacs.004 OrgnlGrpInf missing OrgnlMsgId", ErrInvalidISO20022)
		}
		var omCre time.Time
		if strings.TrimSpace(doc.PmtRtr.OrgnlGrpInf.OrgnlCreDtTm) != "" {
			omCre, err = parseRFC3339Strict(doc.PmtRtr.OrgnlGrpInf.OrgnlCreDtTm, "pacs.004.OrgnlGrpInf.OrgnlCreDtTm")
			if err != nil {
				return nil, err
			}
		}
		rootOrigGrp = &Pacs004OriginalGroupInfo{
			OriginalMessageID:        omID,
			OriginalMessageName:      omNm,
			OriginalCreationDateTime: omCre,
		}
	}

	seenRtrID := make(map[string]struct{}, len(rawTxs))
	txs := make([]Pacs004ReturnTx, 0, len(rawTxs))
	var sumMinor int64

	for i, rtx := range rawTxs {
		rtrID := strings.TrimSpace(rtx.RtrId)
		if rtrID == "" {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] missing RtrId", ErrInvalidISO20022, i)
		}
		if _, dup := seenRtrID[rtrID]; dup {
			return nil, fmt.Errorf("%w: duplicate RtrId %q in pacs.004", ErrInvalidISO20022, rtrID)
		}
		seenRtrID[rtrID] = struct{}{}

		uetr := strings.TrimSpace(rtx.OrgnlUETR)
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d]: %w", ErrInvalidISO20022, i, err)
		}
		origE2E := strings.TrimSpace(rtx.OrgnlEndToEndId)
		if origE2E == "" {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] missing OrgnlEndToEndId", ErrInvalidISO20022, i)
		}

		txCur := strings.ToUpper(strings.TrimSpace(rtx.RtrdIntrBkSttlmAmt.Ccy))
		if txCur != hdrCur {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] currency %s != header currency %s",
				ErrInvalidISO20022, i, txCur, hdrCur)
		}
		rtrMinor, err := parsePositiveISO20022Amount(rtx.RtrdIntrBkSttlmAmt.Value, txCur, fmt.Sprintf("TxInf[%d].RtrdIntrBkSttlmAmt", i))
		if err != nil {
			return nil, err
		}

		var origMinor int64
		if rtx.OrgnlIntrBkSttlmAmt != nil {
			origCur := strings.ToUpper(strings.TrimSpace(rtx.OrgnlIntrBkSttlmAmt.Ccy))
			if origCur != "" && origCur != txCur {
				return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] OrgnlIntrBkSttlmAmt currency %s != %s",
					ErrInvalidISO20022, i, origCur, txCur)
			}
			origMinor, err = parsePositiveISO20022Amount(rtx.OrgnlIntrBkSttlmAmt.Value, txCur, fmt.Sprintf("TxInf[%d].OrgnlIntrBkSttlmAmt", i))
			if err != nil {
				return nil, err
			}
			if rtrMinor > origMinor {
				return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] RtrdIntrBkSttlmAmt (%d) exceeds OrgnlIntrBkSttlmAmt (%d)",
					ErrInvalidISO20022, i, rtrMinor, origMinor)
			}
		}

		var origSttlmDt string
		if strings.TrimSpace(rtx.OrgnlIntrBkSttlmDt) != "" {
			origSttlmDt, err = parseISODateStrict(rtx.OrgnlIntrBkSttlmDt, fmt.Sprintf("TxInf[%d].OrgnlIntrBkSttlmDt", i))
			if err != nil {
				return nil, err
			}
		}

		chrgBr := strings.ToUpper(strings.TrimSpace(rtx.ChrgBr))
		if chrgBr != "" && !isValidChargeBearer(chrgBr) {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] invalid ChrgBr %q", ErrInvalidISO20022, i, rtx.ChrgBr)
		}

		var charges []Pacs004ChargeInfo
		for cIdx, xch := range rtx.ChrgsInf {
			chCur := strings.ToUpper(strings.TrimSpace(xch.Amt.Ccy))
			if _, err := CurrencyScale(chCur); err != nil {
				return nil, fmt.Errorf("%w: pacs.004 TxInf[%d].ChrgsInf[%d].Ccy: %w", ErrInvalidISO20022, i, cIdx, err)
			}
			chMinor, err := parsePositiveISO20022Amount(xch.Amt.Value, chCur, fmt.Sprintf("TxInf[%d].ChrgsInf[%d].Amt", i, cIdx))
			if err != nil {
				return nil, err
			}
			chAgt, err := fromXMLPacsAgent(xch.Agt, fmt.Sprintf("pacs.004.TxInf[%d].ChrgsInf[%d].Agt", i, cIdx))
			if err != nil {
				return nil, err
			}
			charges = append(charges, Pacs004ChargeInfo{
				AmountMinor: chMinor,
				Currency:    chCur,
				Agent:       chAgt,
			})
		}

		rsnCd := strings.ToUpper(strings.TrimSpace(rtx.RtrRsnInf.Rsn.Cd))
		if rsnCd == "" {
			rsnCd = strings.ToUpper(strings.TrimSpace(rtx.RtrRsnInf.Rsn.Prtry))
		}
		if rsnCd == "" {
			return nil, fmt.Errorf("%w: pacs.004 TxInf[%d] missing RtrRsnInf/Rsn/Cd", ErrInvalidISO20022, i)
		}

		instg, err := fromXMLPacsAgent(rtx.InstgAgt, fmt.Sprintf("pacs.004.TxInf[%d].InstgAgt", i))
		if err != nil {
			return nil, err
		}
		instd, err := fromXMLPacsAgent(rtx.InstdAgt, fmt.Sprintf("pacs.004.TxInf[%d].InstdAgt", i))
		if err != nil {
			return nil, err
		}

		nextSum, ok := safeAddInt64(sumMinor, rtrMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		sumMinor = nextSum

		var origMsgID, origMsgNm string
		var origCreDt time.Time
		if rtx.OrgnlGrpInf != nil {
			origMsgID = strings.TrimSpace(rtx.OrgnlGrpInf.OrgnlMsgId)
			origMsgNm = strings.TrimSpace(rtx.OrgnlGrpInf.OrgnlMsgNmId)
			if strings.TrimSpace(rtx.OrgnlGrpInf.OrgnlCreDtTm) != "" {
				origCreDt, err = parseRFC3339Strict(rtx.OrgnlGrpInf.OrgnlCreDtTm, fmt.Sprintf("TxInf[%d].OrgnlGrpInf.OrgnlCreDtTm", i))
				if err != nil {
					return nil, err
				}
			}
		}

		txs = append(txs, Pacs004ReturnTx{
			ReturnID:                  rtrID,
			OriginalMessageID:         origMsgID,
			OriginalMessageName:       origMsgNm,
			OriginalCreationDateTime:  origCreDt,
			OriginalInstructionID:     strings.TrimSpace(rtx.OrgnlInstrId),
			OriginalEndToEndID:        origE2E,
			OriginalTxID:              strings.TrimSpace(rtx.OrgnlTxId),
			OriginalUETR:              uetr,
			Currency:                  txCur,
			OriginalInterbankAmtMinor: origMinor,
			OriginalSettlementDate:    origSttlmDt,
			ReturnedInterbankAmtMinor: rtrMinor,
			ChargeBearer:              chrgBr,
			ChargesInfo:               charges,
			ReturnReasonCode:          rsnCd,
			AdditionalInfo:            strings.TrimSpace(rtx.RtrRsnInf.AddtlInf),
			InstructingAgent:          instg,
			InstructedAgent:           instd,
		})
	}

	if sumMinor != hdrTotalMinor {
		return nil, fmt.Errorf("%w: pacs.004 control sum mismatch: GrpHdr.TtlRtrdIntrBkSttlmAmt (%d) != sum of TxInf (%d)",
			ErrInvalidISO20022, hdrTotalMinor, sumMinor)
	}

	return &Pacs004PaymentReturn{
		MessageID:                   msgID,
		CreationDateTime:            creDt,
		NumberOfTransactions:        hdrCount,
		TotalReturnedInterbankMinor: hdrTotalMinor,
		Currency:                    hdrCur,
		InterbankSettlementDate:     sttlmDt,
		SettlementMethod:            sttlmMtd,
		ClearingSystem:              net,
		OriginalGroupInfo:           rootOrigGrp,
		Transactions:                txs,
	}, nil
}

// ============================================================================
// 7. Real-Time Liquidity Prefunding & Instant Finality Engine (InstantPaymentRail)
// ============================================================================

// InstantRailConfig configures an InstantPaymentRail over a GeneralLedger and optional LoanServicer.
type InstantRailConfig struct {
	Network                 InstantClearingNetwork `json:"network"`                    // "FDW" or "RTP"
	Currency                string                 `json:"currency"`                   // e.g. "USD"
	InstitutionABA          string                 `json:"institution_aba,omitempty"`  // 9-digit ABA routing number
	InstitutionBIC          string                 `json:"institution_bic,omitempty"`  // 8 or 11-char ISO 9362 BIC
	MaxTxAmountMinor        int64                  `json:"max_tx_amount_minor,omitempty"`
	PrefundedReserveAccount string                 `json:"prefunded_reserve_account"`  // Asset: Fed Master / Joint RTP Prefunded Reserve
	InFlightClearingAccount string                 `json:"in_flight_clearing_account"` // Liability/Clearing Suspense: Instant Outbound Hold
	ReturnSuspenseAccount   string                 `json:"return_suspense_account"`    // Suspense/Clearing for post-settlement returns
	Servicer                *LoanServicer          `json:"-"`
}

// InstantTransferRecord tracks the immutable double-entry trail and finality state of an instant transfer by UETR.
type InstantTransferRecord struct {
	UETR                string                   `json:"uetr"`
	MessageID           string                   `json:"message_id"`
	InstructionID       string                   `json:"instruction_id,omitempty"`
	EndToEndID          string                   `json:"end_to_end_id"`
	Direction           InstantTransferDirection `json:"direction"`
	Network             InstantClearingNetwork   `json:"network"`
	Currency            string                   `json:"currency"`
	AmountMinor         int64                    `json:"amount_minor"`
	ReturnedAmountMinor int64                    `json:"returned_amount_minor"`
	CustomerAccount     string                   `json:"customer_account,omitempty"`
	ExternalAccountKey  string                   `json:"external_account_key,omitempty"`
	LoanID              string                   `json:"loan_id,omitempty"`
	State               InstantTransferState     `json:"state"`
	StatusCode          string                   `json:"status_code"`
	ReasonCode          string                   `json:"reason_code,omitempty"`
	HoldTxID            string                   `json:"hold_tx_id,omitempty"`
	SettlementTxID      string                   `json:"settlement_tx_id,omitempty"`
	ReleaseTxID         string                   `json:"release_tx_id,omitempty"`
	ReturnTxIDs         []string                 `json:"return_tx_ids,omitempty"`
	SubmittedAt         time.Time                `json:"submitted_at"`
	SettledAt           time.Time                `json:"settled_at,omitempty"`
	FinalityMillis      int64                    `json:"finality_millis"`

	encodedXML []byte
}

func cloneInstantRecord(r *InstantTransferRecord) InstantTransferRecord {
	cp := *r
	cp.encodedXML = nil
	if len(r.ReturnTxIDs) > 0 {
		cp.ReturnTxIDs = append([]string(nil), r.ReturnTxIDs...)
	}
	return cp
}

// InstantTransferSummary summarizes outbound finality/rejection settlements processed from a pacs.002.001.10 status report.
type InstantTransferSummary struct {
	MessageID               string                  `json:"message_id"`
	OriginalMessageID       string                  `json:"original_message_id"`
	SettledCount            int                     `json:"settled_count"`
	RejectedCount           int                     `json:"rejected_count"`
	PendingCount            int                     `json:"pending_count"`
	SettledAmountMinor      int64                   `json:"settled_amount_minor"`
	ReleasedHoldAmountMinor int64                   `json:"released_hold_amount_minor"`
	Records                 []InstantTransferRecord `json:"records"`
}

// InstantReturnSummary summarizes post-settlement returns processed from a pacs.004.001.09 return message.
type InstantReturnSummary struct {
	MessageID                string                  `json:"message_id"`
	ReturnedCount            int                     `json:"returned_count"`
	TotalReturnedAmountMinor int64                   `json:"total_returned_amount_minor"`
	ReturnTxIDs              []string                `json:"return_tx_ids"`
	Records                  []InstantTransferRecord `json:"records"`
}

// InstantRailSnapshot reports live liquidity, hold commitments, UETR counts, settled volume, and TrialBalance parity.
type InstantRailSnapshot struct {
	Network                 InstantClearingNetwork `json:"network"`
	Currency                string                 `json:"currency"`
	PendingCount            int                    `json:"pending_count"`
	SettledCount            int                    `json:"settled_count"`
	RejectedCount           int                    `json:"rejected_count"`
	ReturnedCount           int                    `json:"returned_count"`
	PartiallyReturnedCount  int                    `json:"partially_returned_count"`
	PrefundedReserveMinor   int64                  `json:"prefunded_reserve_minor"`
	InFlightHoldMinor       int64                  `json:"in_flight_hold_minor"`
	AvailableLiquidityMinor int64                  `json:"available_liquidity_minor"`
	OutboundSettledMinor    int64                  `json:"outbound_settled_minor"`
	InboundSettledMinor     int64                  `json:"inbound_settled_minor"`
	ReturnedVolumeMinor     int64                  `json:"returned_volume_minor"`
	NetSettledVolumeMinor   int64                  `json:"net_settled_volume_minor"`
	TrialBalanceOK          bool                   `json:"trial_balance_ok"`
}

type processedInstantReturn struct {
	returnID   string
	uetr       string
	amount     int64
	reasonCode string
	txIDs      []string
}

// InstantPaymentRail coordinates FedNow / RTP liquidity prefunding, UETR-idempotent outbound holds,
// sub-second pacs.002 finality/rejection clearing, inbound credit + loan payoffs, and pacs.004 post-settlement returns.
type InstantPaymentRail struct {
	mu                   sync.RWMutex
	gl                   *GeneralLedger
	cfg                  InstantRailConfig
	institutionAgent     PacsAgent
	inFlightHoldMinor    int64
	outboundSettledMinor int64
	inboundSettledMinor  int64
	returnedVolumeMinor  int64
	transfers            map[string]*InstantTransferRecord
	transferOrder        []string
	processedReturns     map[string]processedInstantReturn
}

// NewInstantPaymentRail validates cfg, ensures the reserve/clearing/suspense Chart-of-Accounts accounts
// exist with compatible currency and normal-balance types on gl, and returns a thread-safe InstantPaymentRail.
func NewInstantPaymentRail(gl *GeneralLedger, cfg InstantRailConfig) (*InstantPaymentRail, error) {
	if gl == nil {
		return nil, fmt.Errorf("%w: general ledger must not be nil", ErrInvalidInstantRailConfig)
	}
	net, err := validateClearingNetwork(cfg.Network)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidInstantRailConfig, err)
	}
	cur := strings.ToUpper(strings.TrimSpace(cfg.Currency))
	if cur == "" {
		cur = "USD"
	}
	if _, err := CurrencyScale(cur); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidInstantRailConfig, err)
	}
	if cfg.MaxTxAmountMinor < 0 {
		return nil, fmt.Errorf("%w: max_tx_amount_minor cannot be negative", ErrInvalidInstantRailConfig)
	}

	instAgent, err := normalizeAndValidatePacsAgent(PacsAgent{
		ABARouting: cfg.InstitutionABA,
		BICFI:      cfg.InstitutionBIC,
	}, "InstantRailConfig.Institution")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidInstantRailConfig, err)
	}

	reserveAcc := strings.TrimSpace(cfg.PrefundedReserveAccount)
	inFlightAcc := strings.TrimSpace(cfg.InFlightClearingAccount)
	if reserveAcc == "" || inFlightAcc == "" {
		return nil, fmt.Errorf("%w: prefunded_reserve_account and in_flight_clearing_account are required", ErrInvalidInstantRailConfig)
	}
	if reserveAcc == inFlightAcc {
		return nil, fmt.Errorf("%w: prefunded_reserve_account and in_flight_clearing_account must be distinct", ErrInvalidInstantRailConfig)
	}
	retSuspAcc := strings.TrimSpace(cfg.ReturnSuspenseAccount)
	if retSuspAcc == "" {
		retSuspAcc = inFlightAcc + ":return_suspense"
	}
	if retSuspAcc == reserveAcc || retSuspAcc == inFlightAcc {
		return nil, fmt.Errorf("%w: return_suspense_account must be distinct from reserve and in-flight accounts", ErrInvalidInstantRailConfig)
	}

	// Register or validate PrefundedReserveAccount (Asset, debit-normal)
	if sp, exists := gl.Account(reserveAcc); exists {
		if sp.Currency != cur || sp.Type != AccountAsset {
			return nil, fmt.Errorf("%w: prefunded_reserve_account %q must be %s ASSET (got %s %s)",
				ErrInvalidInstantRailConfig, reserveAcc, cur, sp.Currency, sp.Type)
		}
	} else {
		if err := gl.RegisterAccount(AccountSpec{
			ID:                 reserveAcc,
			Name:               string(net) + " Prefunded Clearing Reserve",
			Type:               AccountAsset,
			Currency:           cur,
			EnforceNonNegative: true,
		}); err != nil {
			return nil, err
		}
	}

	// Register or validate InFlightClearingAccount (Liability/credit-normal suspense)
	if sp, exists := gl.Account(inFlightAcc); exists {
		if sp.Currency != cur || sp.Type.IsDebitNormal() {
			return nil, fmt.Errorf("%w: in_flight_clearing_account %q must be %s credit-normal LIABILITY (got %s %s)",
				ErrInvalidInstantRailConfig, inFlightAcc, cur, sp.Currency, sp.Type)
		}
	} else {
		if err := gl.RegisterAccount(AccountSpec{
			ID:                 inFlightAcc,
			Name:               string(net) + " Outbound In-Flight Clearing Hold",
			Type:               AccountLiability,
			Currency:           cur,
			EnforceNonNegative: true,
		}); err != nil {
			return nil, err
		}
	}

	// Register or validate ReturnSuspenseAccount (Liability/credit-normal suspense)
	if sp, exists := gl.Account(retSuspAcc); exists {
		if sp.Currency != cur || sp.Type.IsDebitNormal() {
			return nil, fmt.Errorf("%w: return_suspense_account %q must be %s credit-normal LIABILITY (got %s %s)",
				ErrInvalidInstantRailConfig, retSuspAcc, cur, sp.Currency, sp.Type)
		}
	} else {
		if err := gl.RegisterAccount(AccountSpec{
			ID:                 retSuspAcc,
			Name:               string(net) + " Post-Settlement Return Suspense",
			Type:               AccountLiability,
			Currency:           cur,
			EnforceNonNegative: true,
		}); err != nil {
			return nil, err
		}
	}

	normCfg := cfg
	normCfg.Network = net
	normCfg.Currency = cur
	normCfg.InstitutionABA = instAgent.ABARouting
	normCfg.InstitutionBIC = instAgent.BICFI
	normCfg.PrefundedReserveAccount = reserveAcc
	normCfg.InFlightClearingAccount = inFlightAcc
	normCfg.ReturnSuspenseAccount = retSuspAcc

	return &InstantPaymentRail{
		gl:               gl,
		cfg:              normCfg,
		institutionAgent: instAgent,
		inFlightHoldMinor: gl.Balance(inFlightAcc),
		transfers:        make(map[string]*InstantTransferRecord),
		processedReturns: make(map[string]processedInstantReturn),
	}, nil
}

// EffectiveMaxTxAmountMinor returns the configured MaxTxAmountMinor override or the default network limit.
func (r *InstantPaymentRail) EffectiveMaxTxAmountMinor() int64 {
	return effectiveLimitMinor(r.cfg.Network, r.cfg.MaxTxAmountMinor)
}

func resolveUnixTimestamp(ts int64) time.Time {
	if ts <= 0 {
		return time.Now().UTC()
	}
	if ts >= 1_000_000_000_000_000 {
		return time.Unix(0, ts).UTC()
	}
	if ts >= 1_000_000_000_000 {
		return time.UnixMilli(ts).UTC()
	}
	return time.Unix(ts, 0).UTC()
}

func (r *InstantPaymentRail) isOverdraftAllowedOnGL(accountID string) bool {
	r.gl.mu.RLock()
	defer r.gl.mu.RUnlock()
	return r.gl.allowOverdraft[strings.TrimSpace(accountID)]
}

func (r *InstantPaymentRail) ensureSpendableBalance(accountID string, amountMinor int64) error {
	acc := strings.TrimSpace(accountID)
	if sp, registered := r.gl.Account(acc); registered {
		if sp.Currency != r.cfg.Currency {
			return fmt.Errorf("%w: account %q currency %s != rail currency %s",
				ErrCurrencyMismatch, acc, sp.Currency, r.cfg.Currency)
		}
		if !sp.Type.IsDebitNormal() && !r.isOverdraftAllowedOnGL(acc) {
			bal := r.gl.Balance(acc)
			if bal < amountMinor {
				return fmt.Errorf("%w: customer account %q balance %d < transfer amount %d",
					ErrInsufficientBalance, acc, bal, amountMinor)
			}
		}
		return nil
	}
	if !r.isOverdraftAllowedOnGL(acc) {
		bal := r.gl.Balance(acc)
		if bal < amountMinor {
			return fmt.Errorf("%w: account %q balance %d < transfer amount %d",
				ErrInsufficientBalance, acc, bal, amountMinor)
		}
	}
	return nil
}

func (r *InstantPaymentRail) ensureOperatingCashBalance(operatingCashAccount string, amountMinor int64) error {
	acc := strings.TrimSpace(operatingCashAccount)
	if sp, registered := r.gl.Account(acc); registered {
		if sp.Currency != r.cfg.Currency {
			return fmt.Errorf("%w: operating cash account %q currency %s != %s",
				ErrCurrencyMismatch, acc, sp.Currency, r.cfg.Currency)
		}
		if sp.Type.IsDebitNormal() && !r.isOverdraftAllowedOnGL(acc) {
			bal := r.gl.Balance(acc)
			if bal < amountMinor {
				return fmt.Errorf("%w: operating cash account %q balance %d < prefund amount %d",
					ErrInsufficientBalance, acc, bal, amountMinor)
			}
		}
	}
	return nil
}

func (r *InstantPaymentRail) availableLiquidityLocked() int64 {
	reserve := r.gl.Balance(r.cfg.PrefundedReserveAccount)
	avail := reserve - r.inFlightHoldMinor
	if avail < 0 {
		return 0
	}
	return avail
}

// FundReserve prefunds the FedNow / RTP master clearing reserve from operatingCashAccount
// via an atomic balanced transaction (Debit PrefundedReserveAccount / Credit operatingCashAccount).
func (r *InstantPaymentRail) FundReserve(txID string, operatingCashAccount string, amountMinor int64, timestamp int64) error {
	id := strings.TrimSpace(txID)
	opAcc := strings.TrimSpace(operatingCashAccount)
	if id == "" {
		return ErrInvalidTxID
	}
	if opAcc == "" {
		return ErrAccountNotFound
	}
	if amountMinor <= 0 {
		return fmt.Errorf("%w: prefund amount_minor (%d) must be > 0", ErrUnbalancedPostings, amountMinor)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if err := r.ensureOperatingCashBalance(opAcc, amountMinor); err != nil {
		return err
	}

	_, err := r.gl.CommitTransaction(Transaction{
		TxID:           id,
		IdempotencyKey: id,
		Description:    fmt.Sprintf("prefund %s instant clearing reserve", r.cfg.Network),
		Timestamp:      resolveUnixTimestamp(timestamp),
		Postings: []Posting{
			{
				AccountID:   r.cfg.PrefundedReserveAccount,
				Type:        EntryDebit,
				AmountCents: amountMinor,
				Currency:    r.cfg.Currency,
				Memo:        "prefund instant reserve",
			},
			{
				AccountID:   opAcc,
				Type:        EntryCredit,
				AmountCents: amountMinor,
				Currency:    r.cfg.Currency,
				Memo:        "transfer to instant reserve",
			},
		},
	})
	return err
}

// InFlightHoldMinor returns the total uncommitted outbound instant-payment holds currently in flight.
func (r *InstantPaymentRail) InFlightHoldMinor() int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.inFlightHoldMinor
}

// AvailableLiquidityMinor returns PrefundedReserveAccount balance minus uncommitted outbound in-flight holds.
func (r *InstantPaymentRail) AvailableLiquidityMinor() int64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.availableLiquidityLocked()
}

// GetTransfer returns a snapshot of an instant transfer tracked by its UUIDv4 UETR.
func (r *InstantPaymentRail) GetTransfer(uetr string) (*InstantTransferRecord, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rec, ok := r.transfers[strings.TrimSpace(uetr)]
	if !ok {
		return nil, false
	}
	cp := cloneInstantRecord(rec)
	return &cp, true
}

// SubmitOutboundPacs008 validates tx, enforces UETR idempotency, network per-tx limits (AM02),
// and prefunded reserve liquidity (AM04), atomically holds customer funds into InFlightClearingAccount,
// and emits canonical pacs.008.001.08 XML.
func (r *InstantPaymentRail) SubmitOutboundPacs008(
	customerAccount string,
	tx Pacs008TxInfo,
	msgID string,
	now time.Time,
) (*InstantTransferRecord, []byte, error) {
	custAcc := strings.TrimSpace(customerAccount)
	if custAcc == "" {
		return nil, nil, ErrAccountNotFound
	}
	uetr := strings.TrimSpace(tx.UETR)
	if err := ValidateUETR(uetr); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrInvalidISO20022, err)
	}
	tx.UETR = uetr
	if strings.TrimSpace(tx.Currency) == "" {
		tx.Currency = r.cfg.Currency
	}
	txCur := strings.ToUpper(strings.TrimSpace(tx.Currency))
	if txCur != r.cfg.Currency {
		return nil, nil, fmt.Errorf("%w: tx currency %s != rail currency %s", ErrCurrencyMismatch, txCur, r.cfg.Currency)
	}
	tx.Currency = txCur

	if tx.InstructingAgent.ABARouting == "" && tx.InstructingAgent.BICFI == "" {
		tx.InstructingAgent = r.institutionAgent
	}
	if strings.TrimSpace(msgID) == "" {
		msgID = "PACS008-" + uetr[:8]
	} else {
		msgID = strings.TrimSpace(msgID)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// 1. Idempotency check by UETR
	if existing, exists := r.transfers[uetr]; exists {
		e2e := strings.TrimSpace(tx.EndToEndID)
		cdtrKey := tx.CreditorAccountKey()
		if existing.Direction == InstantDirectionOutbound &&
			existing.CustomerAccount == custAcc &&
			existing.AmountMinor == tx.AmountMinor &&
			existing.Currency == txCur &&
			existing.EndToEndID == e2e &&
			existing.ExternalAccountKey == cdtrKey {
			cp := cloneInstantRecord(existing)
			return &cp, append([]byte(nil), existing.encodedXML...), nil
		}
		return nil, nil, fmt.Errorf("%w: UETR %s already submitted with conflicting parameters", ErrInstantConflict, uetr)
	}

	// 2. Encode & validate pacs.008.001.08 (enforces AM02 MaxTxAmountMinor, ABA/BIC/IBAN, positive amount)
	pacsMsg := Pacs008CreditTransfer{
		MessageID:               msgID,
		CreationDateTime:        now,
		InterbankSettlementDate: now.UTC().Format("2006-01-02"),
		SettlementMethod:        "CLRG",
		ClearingSystem:          r.cfg.Network,
		Currency:                r.cfg.Currency,
		MaxTxAmountMinor:        r.EffectiveMaxTxAmountMinor(),
		Transactions:            []Pacs008TxInfo{tx},
	}
	xmlBytes, err := EncodeISO20022Pacs008(pacsMsg)
	if err != nil {
		return nil, nil, err
	}

	// 3. Enforce prefunded FedNow / RTP liquidity availability (AM04)
	avail := r.availableLiquidityLocked()
	if avail < tx.AmountMinor {
		return nil, nil, fmt.Errorf("%w: available liquidity %d < transfer amount %d",
			ErrInsufficientPrefundedLiquidity, avail, tx.AmountMinor)
	}

	// 4. Verify customer spendable balance
	if err := r.ensureSpendableBalance(custAcc, tx.AmountMinor); err != nil {
		return nil, nil, err
	}

	// 5. Commit atomic outbound hold: Debit customerAccount / Credit InFlightClearingAccount
	holdTxID := "inst-hold-" + uetr
	if _, err := r.gl.CommitTransaction(Transaction{
		TxID:           holdTxID,
		IdempotencyKey: holdTxID,
		ExternalRef:    uetr,
		Description:    fmt.Sprintf("%s instant outbound hold %s", r.cfg.Network, uetr),
		Timestamp:      now,
		Postings: []Posting{
			{
				AccountID:   custAcc,
				Type:        EntryDebit,
				AmountCents: tx.AmountMinor,
				Currency:    r.cfg.Currency,
				Memo:        "instant outbound hold " + strings.TrimSpace(tx.EndToEndID),
			},
			{
				AccountID:   r.cfg.InFlightClearingAccount,
				Type:        EntryCredit,
				AmountCents: tx.AmountMinor,
				Currency:    r.cfg.Currency,
				Memo:        "in-flight clearing hold " + uetr,
			},
		},
	}); err != nil {
		return nil, nil, err
	}

	r.inFlightHoldMinor += tx.AmountMinor
	rec := &InstantTransferRecord{
		UETR:               uetr,
		MessageID:          msgID,
		InstructionID:      strings.TrimSpace(tx.InstructionID),
		EndToEndID:         strings.TrimSpace(tx.EndToEndID),
		Direction:          InstantDirectionOutbound,
		Network:            r.cfg.Network,
		Currency:           r.cfg.Currency,
		AmountMinor:        tx.AmountMinor,
		CustomerAccount:    custAcc,
		ExternalAccountKey: tx.CreditorAccountKey(),
		State:              InstantStatePending,
		StatusCode:         InstantStatusPending,
		HoldTxID:           holdTxID,
		SubmittedAt:        now,
		encodedXML:         append([]byte(nil), xmlBytes...),
	}
	r.transfers[uetr] = rec
	r.transferOrder = append(r.transferOrder, uetr)

	cp := cloneInstantRecord(rec)
	return &cp, xmlBytes, nil
}

// SettlePacs002XML parses an ISO 20022 pacs.002.001.10 XML callback and processes finality/rejection via SettlePacs002Status.
func (r *InstantPaymentRail) SettlePacs002XML(xmlData []byte) (*InstantTransferSummary, error) {
	rep, err := ParseISO20022Pacs002(xmlData)
	if err != nil {
		return nil, err
	}
	return r.SettlePacs002Status(rep)
}

// SettlePacs002Status processes a pacs.002.001.10 status report:
//   - ACSC / ACCC: atomically clears InFlightClearingAccount against PrefundedReserveAccount, marks InstantStateSettled,
//     and records sub-second FinalityMillis (idempotent on duplicate ACSC/ACCC).
//   - RJCT: atomically releases InFlightClearingAccount hold back to customerAccount with zero leaked balance.
func (r *InstantPaymentRail) SettlePacs002Status(xmlOrReport *Pacs002StatusReport) (*InstantTransferSummary, error) {
	if xmlOrReport == nil {
		return nil, fmt.Errorf("%w: nil Pacs002StatusReport", ErrInvalidISO20022)
	}
	if len(xmlOrReport.Transactions) == 0 {
		return nil, fmt.Errorf("%w: Pacs002StatusReport contains zero TxInfAndSts items", ErrInvalidISO20022)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Pre-validate every item in the batch before mutating ledger state
	for i, st := range xmlOrReport.Transactions {
		uetr := strings.TrimSpace(st.OriginalUETR)
		if err := ValidateUETR(uetr); err != nil {
			return nil, fmt.Errorf("%w: TxInfAndSts[%d]: %w", ErrInvalidISO20022, i, err)
		}
		sts := strings.ToUpper(strings.TrimSpace(st.TransactionStatus))
		if !isValidInstantTxStatus(sts) {
			return nil, fmt.Errorf("%w: TxInfAndSts[%d] invalid status %q", ErrInvalidISO20022, i, st.TransactionStatus)
		}
		if sts == InstantStatusRejected && strings.TrimSpace(st.ReasonCode) == "" {
			return nil, fmt.Errorf("%w: TxInfAndSts[%d] RJCT requires ReasonCode", ErrInvalidISO20022, i)
		}
		rec, ok := r.transfers[uetr]
		if !ok || rec.Direction != InstantDirectionOutbound {
			return nil, fmt.Errorf("%w: outbound UETR %s", ErrInstantTransferNotFound, uetr)
		}
		switch sts {
		case InstantStatusSettled, InstantStatusAcceptedCustomer:
			if rec.State == InstantStateSettled {
				continue // idempotent replay
			}
			if rec.State != InstantStatePending {
				return nil, fmt.Errorf("%w: UETR %s in state %s cannot transition to SETTLED", ErrInstantConflict, uetr, rec.State)
			}
			if r.gl.Balance(r.cfg.PrefundedReserveAccount) < rec.AmountMinor {
				return nil, fmt.Errorf("%w: reserve balance %d < settlement %d",
					ErrInsufficientPrefundedLiquidity, r.gl.Balance(r.cfg.PrefundedReserveAccount), rec.AmountMinor)
			}
		case InstantStatusRejected:
			rsn := strings.ToUpper(strings.TrimSpace(st.ReasonCode))
			if rec.State == InstantStateRejected {
				if rec.ReasonCode != "" && rsn != "" && rec.ReasonCode != rsn {
					return nil, fmt.Errorf("%w: UETR %s already rejected with %s (got %s)", ErrInstantConflict, uetr, rec.ReasonCode, rsn)
				}
				continue // idempotent replay
			}
			if rec.State != InstantStatePending {
				return nil, fmt.Errorf("%w: UETR %s in state %s cannot transition to REJECTED", ErrInstantConflict, uetr, rec.State)
			}
		case InstantStatusAcceptedTech, InstantStatusPending:
			if rec.State != InstantStatePending && rec.State != InstantStateSettled {
				return nil, fmt.Errorf("%w: UETR %s in state %s cannot accept %s", ErrInstantConflict, uetr, rec.State, sts)
			}
		}
	}

	summary := &InstantTransferSummary{
		MessageID:         strings.TrimSpace(xmlOrReport.MessageID),
		OriginalMessageID: strings.TrimSpace(xmlOrReport.OriginalMessageID),
		Records:           make([]InstantTransferRecord, 0, len(xmlOrReport.Transactions)),
	}

	for _, st := range xmlOrReport.Transactions {
		uetr := strings.TrimSpace(st.OriginalUETR)
		sts := strings.ToUpper(strings.TrimSpace(st.TransactionStatus))
		rec := r.transfers[uetr]

		settledAt := st.AcceptanceDateTime
		if settledAt.IsZero() {
			settledAt = xmlOrReport.CreationDateTime
		}
		if settledAt.IsZero() {
			settledAt = time.Now().UTC()
		}

		switch sts {
		case InstantStatusSettled, InstantStatusAcceptedCustomer:
			if rec.State == InstantStateSettled {
				summary.Records = append(summary.Records, cloneInstantRecord(rec))
				continue
			}
			settleTxID := "inst-settle-" + uetr
			if _, err := r.gl.CommitTransaction(Transaction{
				TxID:           settleTxID,
				IdempotencyKey: settleTxID,
				ExternalRef:    uetr,
				Description:    fmt.Sprintf("%s instant finality settlement (%s) %s", r.cfg.Network, sts, uetr),
				Timestamp:      settledAt,
				Postings: []Posting{
					{
						AccountID:   r.cfg.InFlightClearingAccount,
						Type:        EntryDebit,
						AmountCents: rec.AmountMinor,
						Currency:    r.cfg.Currency,
						Memo:        "clear outbound in-flight hold " + uetr,
					},
					{
						AccountID:   r.cfg.PrefundedReserveAccount,
						Type:        EntryCredit,
						AmountCents: rec.AmountMinor,
						Currency:    r.cfg.Currency,
						Memo:        "prefunded reserve finality " + uetr,
					},
				},
			}); err != nil {
				return nil, err
			}

			r.inFlightHoldMinor -= rec.AmountMinor
			r.outboundSettledMinor += rec.AmountMinor
			latMs := settledAt.Sub(rec.SubmittedAt).Milliseconds()
			if latMs < 0 {
				latMs = 0
			}
			rec.State = InstantStateSettled
			rec.StatusCode = sts
			rec.SettlementTxID = settleTxID
			rec.SettledAt = settledAt
			rec.FinalityMillis = latMs

			summary.SettledCount++
			summary.SettledAmountMinor += rec.AmountMinor
			summary.Records = append(summary.Records, cloneInstantRecord(rec))

		case InstantStatusRejected:
			rsn := strings.ToUpper(strings.TrimSpace(st.ReasonCode))
			if rec.State == InstantStateRejected {
				summary.Records = append(summary.Records, cloneInstantRecord(rec))
				continue
			}
			relTxID := "inst-rjct-" + uetr
			if _, err := r.gl.CommitTransaction(Transaction{
				TxID:           relTxID,
				IdempotencyKey: relTxID,
				ExternalRef:    uetr,
				Description:    fmt.Sprintf("%s instant rejection hold release (%s) %s", r.cfg.Network, rsn, uetr),
				Timestamp:      settledAt,
				Postings: []Posting{
					{
						AccountID:   r.cfg.InFlightClearingAccount,
						Type:        EntryDebit,
						AmountCents: rec.AmountMinor,
						Currency:    r.cfg.Currency,
						Memo:        "release rejected in-flight hold " + uetr,
					},
					{
						AccountID:   rec.CustomerAccount,
						Type:        EntryCredit,
						AmountCents: rec.AmountMinor,
						Currency:    r.cfg.Currency,
						Memo:        "restore customer funds after RJCT " + rsn,
					},
				},
			}); err != nil {
				return nil, err
			}

			r.inFlightHoldMinor -= rec.AmountMinor
			rec.State = InstantStateRejected
			rec.StatusCode = InstantStatusRejected
			rec.ReasonCode = rsn
			rec.ReleaseTxID = relTxID
			rec.SettledAt = settledAt

			summary.RejectedCount++
			summary.ReleasedHoldAmountMinor += rec.AmountMinor
			summary.Records = append(summary.Records, cloneInstantRecord(rec))

		case InstantStatusAcceptedTech, InstantStatusPending:
			if rec.State == InstantStatePending {
				rec.StatusCode = sts
			}
			summary.PendingCount++
			summary.Records = append(summary.Records, cloneInstantRecord(rec))
		}
	}

	return summary, nil
}

func tokenizeLoanCandidateRefs(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', ':', '/', '|', ',', ';', '=', '#', '(', ')', '[', ']':
			return true
		default:
			return false
		}
	})
}

func (s *LoanServicer) findMatchingLoanID(endToEndID, remittance string) string {
	if s == nil {
		return ""
	}
	e2e := strings.TrimSpace(endToEndID)
	rmt := strings.TrimSpace(remittance)

	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.loans) == 0 {
		return ""
	}
	if _, ok := s.loans[e2e]; ok {
		return e2e
	}
	if _, ok := s.loans[rmt]; ok {
		return rmt
	}

	for _, tok := range tokenizeLoanCandidateRefs(e2e + " " + rmt) {
		if _, ok := s.loans[tok]; ok {
			return tok
		}
	}

	ids := make([]string, 0, len(s.loans))
	for id := range s.loans {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if len(ids[i]) != len(ids[j]) {
			return len(ids[i]) > len(ids[j])
		}
		return ids[i] < ids[j]
	})
	combined := e2e + " " + rmt
	for _, id := range ids {
		idx := strings.Index(combined, id)
		if idx >= 0 {
			end := idx + len(id)
			nextIsDigitOrAlpha := end < len(combined) &&
				((combined[end] >= '0' && combined[end] <= '9') ||
					(combined[end] >= 'A' && combined[end] <= 'Z') ||
					(combined[end] >= 'a' && combined[end] <= 'z'))
			if !nextIsDigitOrAlpha {
				return id
			}
		}
	}
	return ""
}

func (s *LoanServicer) applyInboundInstantPayment(
	gl *GeneralLedger,
	loanID string,
	reserveAccount string,
	uetr string,
	amountMinor int64,
	now time.Time,
) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	acct, ok := s.loans[loanID]
	if !ok {
		return "", fmt.Errorf("%w: %q", ErrLoanNotFound, loanID)
	}

	// If borrower sends an unbilled mid-cycle payoff covering stub interest, accrue stub interest first
	totalCurrentlyBilled := acct.UnpaidFeesMinor + acct.AccruedUnpaidInterestMinor + acct.RemainingPrincipalMinor
	if acct.AccruedUnpaidInterestMinor == 0 && acct.RemainingPrincipalMinor > 0 && amountMinor > totalCurrentlyBilled && acct.Schedule != nil {
		if quote, qErr := QuotePayoff(acct.Spec, acct.Schedule, acct.PaidThroughPeriod, now, acct.UnpaidFeesMinor); qErr == nil && quote.AccruedInterestMinor > 0 {
			stubInt := quote.AccruedInterestMinor
			maxExtra := amountMinor - totalCurrentlyBilled
			if stubInt > maxExtra {
				stubInt = maxExtra
			}
			if stubInt > 0 {
				stubTxID := "inst-loan-stubint-" + uetr
				if _, err := gl.PostInterestAccrual(acct.LedgerAccounts, stubTxID, stubTxID, acct.LoanID, stubInt, now); err != nil {
					return "", err
				}
				acct.AccruedUnpaidInterestMinor += stubInt
			}
		}
	}

	accts := acct.LedgerAccounts
	accts.CashAccountID = reserveAccount
	pmtTxID := "inst-loan-pmt-" + uetr
	rcpt, err := gl.PostLoanPaymentWaterfall(accts, LoanPaymentWaterfallRequest{
		TxID:                    pmtTxID,
		IdempotencyKey:          pmtTxID,
		ExternalRef:             uetr,
		LoanID:                  acct.LoanID,
		PaymentMinor:            amountMinor,
		FeesDueMinor:            acct.UnpaidFeesMinor,
		AccruedInterestDueMinor: acct.AccruedUnpaidInterestMinor,
		PrincipalBalanceMinor:   acct.RemainingPrincipalMinor,
		PostedAt:                now,
	})
	if err != nil {
		return "", err
	}

	acct.UnpaidFeesMinor -= rcpt.AppliedFeesMinor
	acct.AccruedUnpaidInterestMinor -= rcpt.AppliedInterestMinor
	acct.RemainingPrincipalMinor -= rcpt.AppliedPrincipalMinor

	periodNum := acct.PaidThroughPeriod + 1
	acct.BilledPeriods = append(acct.BilledPeriods, LoanHistoricalPeriod{
		PeriodNumber:            periodNum,
		AccrualStartDate:        now,
		DueDate:                 now,
		AppliedRateBps:          acct.CurrentRateBps,
		BeginningPrincipalMinor: acct.RemainingPrincipalMinor + rcpt.AppliedPrincipalMinor,
		PrincipalPaidMinor:      rcpt.AppliedPrincipalMinor,
		InterestPaidMinor:       rcpt.AppliedInterestMinor,
		ServiceFeePaidMinor:     rcpt.AppliedFeesMinor,
		EndingPrincipalMinor:    acct.RemainingPrincipalMinor,
		Paid:                    true,
		CollectionTxID:          pmtTxID,
	})
	if acct.RemainingPrincipalMinor == 0 && acct.Schedule != nil {
		acct.PaidThroughPeriod = len(acct.Schedule.Installments)
	}
	return pmtTxID, nil
}

// ReceiveInboundPacs008 validates an inbound pacs.008.001.08 transfer, evaluates closedAccounts (RJCT AC04)
// and beneficiaryAccountMap (RJCT AC01), atomically credits valid beneficiaries from PrefundedReserveAccount
// (or applies a LoanServicer waterfall payoff when LoanID is referenced), records UETR idempotency,
// and generates the outbound pacs.002.001.10 status report and UTF-8 XML.
func (r *InstantPaymentRail) ReceiveInboundPacs008(
	msg *Pacs008CreditTransfer,
	beneficiaryAccountMap map[string]string,
	closedAccounts map[string]bool,
	now time.Time,
) (*Pacs002StatusReport, []byte, error) {
	if msg == nil {
		return nil, nil, fmt.Errorf("%w: nil Pacs008CreditTransfer", ErrInvalidISO20022)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	// Canonicalize and strictly validate inbound pacs.008 via round-trip encode + parse with rail limit
	msgCheck := *msg
	if msgCheck.MaxTxAmountMinor <= 0 {
		msgCheck.MaxTxAmountMinor = r.EffectiveMaxTxAmountMinor()
	}
	rawCheck, err := EncodeISO20022Pacs008(msgCheck)
	if err != nil {
		return nil, nil, err
	}
	validated, err := ParseISO20022Pacs008WithLimit(rawCheck, r.EffectiveMaxTxAmountMinor())
	if err != nil {
		return nil, nil, err
	}
	if validated.Currency != r.cfg.Currency {
		return nil, nil, fmt.Errorf("%w: inbound pacs.008 currency %s != rail currency %s",
			ErrCurrencyMismatch, validated.Currency, r.cfg.Currency)
	}
	if validated.ClearingSystem != r.cfg.Network {
		return nil, nil, fmt.Errorf("%w: inbound pacs.008 clearing network %s != rail network %s",
			ErrInvalidISO20022, validated.ClearingSystem, r.cfg.Network)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Pre-check UETR idempotency conflicts across batch
	for _, tx := range validated.Transactions {
		if existing, exists := r.transfers[tx.UETR]; exists {
			if existing.Direction != InstantDirectionInbound ||
				existing.AmountMinor != tx.AmountMinor ||
				existing.Currency != tx.Currency ||
				existing.EndToEndID != tx.EndToEndID ||
				existing.ExternalAccountKey != tx.CreditorAccountKey() {
				return nil, nil, fmt.Errorf("%w: inbound UETR %s conflicts with existing record", ErrInstantConflict, tx.UETR)
			}
		}
	}

	txStatuses := make([]Pacs002TxStatus, 0, len(validated.Transactions))
	settledCnt := 0
	rejectedCnt := 0
	effDate := now.UTC().Format("2006-01-02")

	for idx, tx := range validated.Transactions {
		stsID := fmt.Sprintf("STS-%s-%d", validated.MessageID, idx+1)

		// Idempotent replay of previously handled inbound UETR
		if existing, exists := r.transfers[tx.UETR]; exists {
			var eff string
			if existing.StatusCode == InstantStatusSettled {
				settledCnt++
				eff = existing.SettledAt.UTC().Format("2006-01-02")
			} else {
				rejectedCnt++
			}
			txStatuses = append(txStatuses, Pacs002TxStatus{
				StatusID:                stsID,
				OriginalInstructionID:   tx.InstructionID,
				OriginalEndToEndID:      tx.EndToEndID,
				OriginalUETR:            tx.UETR,
				TransactionStatus:       existing.StatusCode,
				ReasonCode:              existing.ReasonCode,
				AcceptanceDateTime:      existing.SettledAt,
				EffectiveSettlementDate: eff,
			})
			continue
		}

		credKey := tx.CreditorAccountKey()
		rawIBAN := strings.TrimSpace(tx.CreditorIBAN)
		rawOthr := strings.TrimSpace(tx.CreditorAccountOther)

		isClosed := false
		if closedAccounts != nil {
			if closedAccounts[credKey] || (rawIBAN != "" && closedAccounts[rawIBAN]) || (rawOthr != "" && closedAccounts[rawOthr]) {
				isClosed = true
			}
		}

		var ledgerBeneficiary string
		if beneficiaryAccountMap != nil {
			if v, ok := beneficiaryAccountMap[credKey]; ok {
				ledgerBeneficiary = strings.TrimSpace(v)
			} else if rawIBAN != "" {
				if v, ok := beneficiaryAccountMap[rawIBAN]; ok {
					ledgerBeneficiary = strings.TrimSpace(v)
				}
			} else if rawOthr != "" {
				if v, ok := beneficiaryAccountMap[rawOthr]; ok {
					ledgerBeneficiary = strings.TrimSpace(v)
				}
			}
		}
		if ledgerBeneficiary != "" && closedAccounts != nil && closedAccounts[ledgerBeneficiary] {
			isClosed = true
		}

		if isClosed {
			rec := &InstantTransferRecord{
				UETR:               tx.UETR,
				MessageID:          validated.MessageID,
				InstructionID:      tx.InstructionID,
				EndToEndID:         tx.EndToEndID,
				Direction:          InstantDirectionInbound,
				Network:            r.cfg.Network,
				Currency:           r.cfg.Currency,
				AmountMinor:        tx.AmountMinor,
				CustomerAccount:    ledgerBeneficiary,
				ExternalAccountKey: credKey,
				State:              InstantStateRejected,
				StatusCode:         InstantStatusRejected,
				ReasonCode:         ReasonClosedAccount,
				SubmittedAt:        validated.CreationDateTime,
				SettledAt:          now,
			}
			r.transfers[tx.UETR] = rec
			r.transferOrder = append(r.transferOrder, tx.UETR)
			rejectedCnt++
			txStatuses = append(txStatuses, Pacs002TxStatus{
				StatusID:              stsID,
				OriginalInstructionID: tx.InstructionID,
				OriginalEndToEndID:    tx.EndToEndID,
				OriginalUETR:          tx.UETR,
				TransactionStatus:     InstantStatusRejected,
				ReasonCode:            ReasonClosedAccount,
				AdditionalInfo:        "beneficiary account closed",
				AcceptanceDateTime:    now,
			})
			continue
		}

		if ledgerBeneficiary == "" {
			rec := &InstantTransferRecord{
				UETR:               tx.UETR,
				MessageID:          validated.MessageID,
				InstructionID:      tx.InstructionID,
				EndToEndID:         tx.EndToEndID,
				Direction:          InstantDirectionInbound,
				Network:            r.cfg.Network,
				Currency:           r.cfg.Currency,
				AmountMinor:        tx.AmountMinor,
				ExternalAccountKey: credKey,
				State:              InstantStateRejected,
				StatusCode:         InstantStatusRejected,
				ReasonCode:         ReasonIncorrectAccount,
				SubmittedAt:        validated.CreationDateTime,
				SettledAt:          now,
			}
			r.transfers[tx.UETR] = rec
			r.transferOrder = append(r.transferOrder, tx.UETR)
			rejectedCnt++
			txStatuses = append(txStatuses, Pacs002TxStatus{
				StatusID:              stsID,
				OriginalInstructionID: tx.InstructionID,
				OriginalEndToEndID:    tx.EndToEndID,
				OriginalUETR:          tx.UETR,
				TransactionStatus:     InstantStatusRejected,
				ReasonCode:            ReasonIncorrectAccount,
				AdditionalInfo:        "unknown beneficiary account",
				AcceptanceDateTime:    now,
			})
			continue
		}

		// Valid beneficiary: check if inbound payment references a serviced loan payoff/payment
		var settleTxID string
		matchedLoanID := r.cfg.Servicer.findMatchingLoanID(tx.EndToEndID, tx.RemittanceUstrd)
		if matchedLoanID != "" {
			var lErr error
			settleTxID, lErr = r.cfg.Servicer.applyInboundInstantPayment(
				r.gl, matchedLoanID, r.cfg.PrefundedReserveAccount, tx.UETR, tx.AmountMinor, now,
			)
			if lErr != nil {
				return nil, nil, lErr
			}
		} else {
			if sp, exists := r.gl.Account(ledgerBeneficiary); exists && sp.Currency != r.cfg.Currency {
				return nil, nil, fmt.Errorf("%w: beneficiary account %q currency %s != %s",
					ErrCurrencyMismatch, ledgerBeneficiary, sp.Currency, r.cfg.Currency)
			}
			settleTxID = "inst-in-" + tx.UETR
			if _, err := r.gl.CommitTransaction(Transaction{
				TxID:           settleTxID,
				IdempotencyKey: settleTxID,
				ExternalRef:    tx.UETR,
				Description:    fmt.Sprintf("%s instant inbound credit %s", r.cfg.Network, tx.UETR),
				Timestamp:      now,
				Postings: []Posting{
					{
						AccountID:   r.cfg.PrefundedReserveAccount,
						Type:        EntryDebit,
						AmountCents: tx.AmountMinor,
						Currency:    r.cfg.Currency,
						Memo:        "inbound instant settlement " + tx.UETR,
					},
					{
						AccountID:   ledgerBeneficiary,
						Type:        EntryCredit,
						AmountCents: tx.AmountMinor,
						Currency:    r.cfg.Currency,
						Memo:        "instant credit " + tx.EndToEndID,
					},
				},
			}); err != nil {
				return nil, nil, err
			}
		}

		r.inboundSettledMinor += tx.AmountMinor
		latMs := now.Sub(validated.CreationDateTime).Milliseconds()
		if latMs < 0 {
			latMs = 0
		}
		rec := &InstantTransferRecord{
			UETR:               tx.UETR,
			MessageID:          validated.MessageID,
			InstructionID:      tx.InstructionID,
			EndToEndID:         tx.EndToEndID,
			Direction:          InstantDirectionInbound,
			Network:            r.cfg.Network,
			Currency:           r.cfg.Currency,
			AmountMinor:        tx.AmountMinor,
			CustomerAccount:    ledgerBeneficiary,
			ExternalAccountKey: credKey,
			LoanID:             matchedLoanID,
			State:              InstantStateSettled,
			StatusCode:         InstantStatusSettled,
			SettlementTxID:     settleTxID,
			SubmittedAt:        validated.CreationDateTime,
			SettledAt:          now,
			FinalityMillis:     latMs,
		}
		r.transfers[tx.UETR] = rec
		r.transferOrder = append(r.transferOrder, tx.UETR)
		settledCnt++

		txStatuses = append(txStatuses, Pacs002TxStatus{
			StatusID:                stsID,
			OriginalInstructionID:   tx.InstructionID,
			OriginalEndToEndID:      tx.EndToEndID,
			OriginalUETR:            tx.UETR,
			TransactionStatus:       InstantStatusSettled,
			AcceptanceDateTime:      now,
			EffectiveSettlementDate: effDate,
		})
	}

	grpSts := InstantStatusSettled
	if settledCnt == 0 && rejectedCnt > 0 {
		grpSts = InstantStatusRejected
	} else if settledCnt > 0 && rejectedCnt > 0 {
		grpSts = InstantStatusPartiallyAccept
	}

	rep := Pacs002StatusReport{
		MessageID:           "PACS002-" + validated.MessageID,
		CreationDateTime:    now,
		InstructingAgent:    r.institutionAgent,
		InstructedAgent:     validated.Transactions[0].InstructingAgent,
		OriginalMessageID:   validated.MessageID,
		OriginalMessageName: "pacs.008.001.08",
		GroupStatus:         grpSts,
		Transactions:        txStatuses,
	}
	repXML, err := EncodeISO20022Pacs002(rep)
	if err != nil {
		return nil, nil, err
	}
	return &rep, repXML, nil
}

// ProcessPacs004Return validates and settles an ISO 20022 pacs.004.001.09 PaymentReturn batch:
// enforces RtrId idempotency, verifies each OrgnlUETR was previously settled, enforces cumulative returned
// amount <= original settled amount, posts balanced reversal legs through ReturnSuspenseAccount between
// PrefundedReserveAccount and customerAccount, and transitions state to InstantStateReturned or InstantStatePartiallyReturned.
func (r *InstantPaymentRail) ProcessPacs004Return(ret *Pacs004PaymentReturn) (*InstantReturnSummary, error) {
	if ret == nil {
		return nil, fmt.Errorf("%w: nil Pacs004PaymentReturn", ErrInvalidISO20022)
	}
	rawCheck, err := EncodeISO20022Pacs004(*ret)
	if err != nil {
		return nil, err
	}
	validated, err := ParseISO20022Pacs004(rawCheck)
	if err != nil {
		return nil, err
	}
	if validated.Currency != r.cfg.Currency {
		return nil, fmt.Errorf("%w: pacs.004 currency %s != rail currency %s",
			ErrCurrencyMismatch, validated.Currency, r.cfg.Currency)
	}
	if validated.ClearingSystem != r.cfg.Network {
		return nil, fmt.Errorf("%w: pacs.004 clearing network %s != rail network %s",
			ErrInvalidISO20022, validated.ClearingSystem, r.cfg.Network)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Pre-validate entire return batch atomically before posting any GL transactions
	stagedCumulative := make(map[string]int64)
	var neededReserveOutflow int64

	for _, rtx := range validated.Transactions {
		if prev, seen := r.processedReturns[rtx.ReturnID]; seen {
			if prev.uetr != rtx.OriginalUETR || prev.amount != rtx.ReturnedInterbankAmtMinor || prev.reasonCode != rtx.ReturnReasonCode {
				return nil, fmt.Errorf("%w: RtrId %q reused with conflicting return payload", ErrInstantConflict, rtx.ReturnID)
			}
			continue
		}

		rec, ok := r.transfers[rtx.OriginalUETR]
		if !ok {
			return nil, fmt.Errorf("%w: OrgnlUETR %s", ErrInstantTransferNotFound, rtx.OriginalUETR)
		}
		if rec.State != InstantStateSettled && rec.State != InstantStatePartiallyReturned {
			return nil, fmt.Errorf("%w: OrgnlUETR %s is in state %s (must be SETTLED or PARTIALLY_RETURNED)",
				ErrInvalidInstantReturn, rtx.OriginalUETR, rec.State)
		}
		if rtx.OriginalInterbankAmtMinor > 0 && rtx.OriginalInterbankAmtMinor != rec.AmountMinor {
			return nil, fmt.Errorf("%w: OrgnlIntrBkSttlmAmt %d != settled amount %d for UETR %s",
				ErrInvalidInstantReturn, rtx.OriginalInterbankAmtMinor, rec.AmountMinor, rtx.OriginalUETR)
		}

		baseRet := rec.ReturnedAmountMinor
		if curStaged, ok := stagedCumulative[rec.UETR]; ok {
			baseRet = curStaged
		}
		nextCum, ok := safeAddInt64(baseRet, rtx.ReturnedInterbankAmtMinor)
		if !ok || nextCum > rec.AmountMinor {
			return nil, fmt.Errorf("%w: cumulative return %d exceeds settled amount %d for UETR %s",
				ErrInvalidInstantReturn, nextCum, rec.AmountMinor, rec.UETR)
		}
		stagedCumulative[rec.UETR] = nextCum

		if rec.Direction == InstantDirectionInbound {
			neededReserveOutflow += rtx.ReturnedInterbankAmtMinor
			if rec.LoanID == "" {
				if err := r.ensureSpendableBalance(rec.CustomerAccount, rtx.ReturnedInterbankAmtMinor); err != nil {
					return nil, err
				}
			} else if rtx.ReturnedInterbankAmtMinor != rec.AmountMinor {
				return nil, fmt.Errorf("%w: serviced loan return on UETR %s requires full return of %d",
					ErrInvalidInstantReturn, rec.UETR, rec.AmountMinor)
			}
		}
	}

	if neededReserveOutflow > 0 && r.availableLiquidityLocked() < neededReserveOutflow {
		return nil, fmt.Errorf("%w: available liquidity %d < outbound return outflow %d",
			ErrInsufficientPrefundedLiquidity, r.availableLiquidityLocked(), neededReserveOutflow)
	}

	postedAt := validated.CreationDateTime
	if postedAt.IsZero() {
		postedAt = time.Now().UTC()
	}

	summary := &InstantReturnSummary{
		MessageID: validated.MessageID,
		Records:   make([]InstantTransferRecord, 0, len(validated.Transactions)),
	}

	for _, rtx := range validated.Transactions {
		if prev, seen := r.processedReturns[rtx.ReturnID]; seen {
			rec := r.transfers[prev.uetr]
			summary.ReturnTxIDs = append(summary.ReturnTxIDs, prev.txIDs...)
			summary.Records = append(summary.Records, cloneInstantRecord(rec))
			continue
		}

		rec := r.transfers[rtx.OriginalUETR]
		var txIDs []string

		if rec.Direction == InstantDirectionOutbound {
			// Inbound pacs.004 returning funds from a previously settled outbound pacs.008:
			// 1. Dr PrefundedReserveAccount / Cr ReturnSuspenseAccount
			// 2. Dr ReturnSuspenseAccount / Cr customerAccount
			suspTxID := "inst-rtr-susp-" + rtx.ReturnID
			if _, err := r.gl.CommitTransaction(Transaction{
				TxID:           suspTxID,
				IdempotencyKey: suspTxID,
				ExternalRef:    rtx.OriginalUETR,
				Description:    fmt.Sprintf("pacs.004 return receipt (%s) %s", rtx.ReturnReasonCode, rtx.ReturnID),
				Timestamp:      postedAt,
				Postings: []Posting{
					{
						AccountID:   r.cfg.PrefundedReserveAccount,
						Type:        EntryDebit,
						AmountCents: rtx.ReturnedInterbankAmtMinor,
						Currency:    r.cfg.Currency,
						Memo:        "reserve credit from pacs.004 " + rtx.ReturnID,
					},
					{
						AccountID:   r.cfg.ReturnSuspenseAccount,
						Type:        EntryCredit,
						AmountCents: rtx.ReturnedInterbankAmtMinor,
						Currency:    r.cfg.Currency,
						Memo:        "return suspense intake " + rtx.ReturnID,
					},
				},
			}); err != nil {
				return nil, err
			}

			custTxID := "inst-rtr-cust-" + rtx.ReturnID
			if _, err := r.gl.CommitTransaction(Transaction{
				TxID:           custTxID,
				IdempotencyKey: custTxID,
				ExternalRef:    rtx.OriginalUETR,
				Description:    fmt.Sprintf("pacs.004 customer return credit (%s) %s", rtx.ReturnReasonCode, rtx.ReturnID),
				Timestamp:      postedAt,
				Postings: []Posting{
					{
						AccountID:   r.cfg.ReturnSuspenseAccount,
						Type:        EntryDebit,
						AmountCents: rtx.ReturnedInterbankAmtMinor,
						Currency:    r.cfg.Currency,
						Memo:        "clear return suspense " + rtx.ReturnID,
					},
					{
						AccountID:   rec.CustomerAccount,
						Type:        EntryCredit,
						AmountCents: rtx.ReturnedInterbankAmtMinor,
						Currency:    r.cfg.Currency,
						Memo:        "returned instant transfer " + rtx.ReturnReasonCode,
					},
				},
			}); err != nil {
				return nil, err
			}
			txIDs = []string{suspTxID, custTxID}
		} else {
			// Outbound pacs.004 returning funds from a previously settled inbound pacs.008:
			if rec.LoanID != "" && r.cfg.Servicer != nil && rec.SettlementTxID != "" {
				revTxID := "inst-rtr-loan-" + rtx.ReturnID
				if _, err := r.gl.ReverseTransaction(
					rec.SettlementTxID,
					revTxID,
					fmt.Sprintf("pacs.004 return (%s) %s", rtx.ReturnReasonCode, rtx.ReturnID),
					postedAt,
				); err != nil {
					return nil, err
				}
				r.cfg.Servicer.applyReturnedSettlementToLoan(PendingSettlementItem{
					ItemID:          rtx.ReturnID,
					LoanID:          rec.LoanID,
					OriginatingTxID: rec.SettlementTxID,
					Direction:       SettlementInboundCollection,
					Currency:        r.cfg.Currency,
					AmountMinor:     rtx.ReturnedInterbankAmtMinor,
				}, 0)
				txIDs = []string{revTxID}
			} else {
				suspTxID := "inst-rtr-susp-" + rtx.ReturnID
				if _, err := r.gl.CommitTransaction(Transaction{
					TxID:           suspTxID,
					IdempotencyKey: suspTxID,
					ExternalRef:    rtx.OriginalUETR,
					Description:    fmt.Sprintf("pacs.004 beneficiary debit (%s) %s", rtx.ReturnReasonCode, rtx.ReturnID),
					Timestamp:      postedAt,
					Postings: []Posting{
						{
							AccountID:   rec.CustomerAccount,
							Type:        EntryDebit,
							AmountCents: rtx.ReturnedInterbankAmtMinor,
							Currency:    r.cfg.Currency,
							Memo:        "debit beneficiary for pacs.004 " + rtx.ReturnID,
						},
						{
							AccountID:   r.cfg.ReturnSuspenseAccount,
							Type:        EntryCredit,
							AmountCents: rtx.ReturnedInterbankAmtMinor,
							Currency:    r.cfg.Currency,
							Memo:        "return suspense staging " + rtx.ReturnID,
						},
					},
				}); err != nil {
					return nil, err
				}

				resvTxID := "inst-rtr-resv-" + rtx.ReturnID
				if _, err := r.gl.CommitTransaction(Transaction{
					TxID:           resvTxID,
					IdempotencyKey: resvTxID,
					ExternalRef:    rtx.OriginalUETR,
					Description:    fmt.Sprintf("pacs.004 reserve settlement (%s) %s", rtx.ReturnReasonCode, rtx.ReturnID),
					Timestamp:      postedAt,
					Postings: []Posting{
						{
							AccountID:   r.cfg.ReturnSuspenseAccount,
							Type:        EntryDebit,
							AmountCents: rtx.ReturnedInterbankAmtMinor,
							Currency:    r.cfg.Currency,
							Memo:        "clear return suspense " + rtx.ReturnID,
						},
						{
							AccountID:   r.cfg.PrefundedReserveAccount,
							Type:        EntryCredit,
							AmountCents: rtx.ReturnedInterbankAmtMinor,
							Currency:    r.cfg.Currency,
							Memo:        "outbound pacs.004 reserve settlement " + rtx.ReturnID,
						},
					},
				}); err != nil {
					return nil, err
				}
				txIDs = []string{suspTxID, resvTxID}
			}
		}

		rec.ReturnedAmountMinor += rtx.ReturnedInterbankAmtMinor
		rec.ReasonCode = rtx.ReturnReasonCode
		rec.ReturnTxIDs = append(rec.ReturnTxIDs, txIDs...)
		if rec.ReturnedAmountMinor == rec.AmountMinor {
			rec.State = InstantStateReturned
		} else {
			rec.State = InstantStatePartiallyReturned
		}

		r.returnedVolumeMinor += rtx.ReturnedInterbankAmtMinor
		r.processedReturns[rtx.ReturnID] = processedInstantReturn{
			returnID:   rtx.ReturnID,
			uetr:       rec.UETR,
			amount:     rtx.ReturnedInterbankAmtMinor,
			reasonCode: rtx.ReturnReasonCode,
			txIDs:      txIDs,
		}

		summary.ReturnedCount++
		summary.TotalReturnedAmountMinor += rtx.ReturnedInterbankAmtMinor
		summary.ReturnTxIDs = append(summary.ReturnTxIDs, txIDs...)
		summary.Records = append(summary.Records, cloneInstantRecord(rec))
	}

	return summary, nil
}

// Snapshot returns an atomic point-in-time operational snapshot of the InstantPaymentRail.
func (r *InstantPaymentRail) Snapshot() InstantRailSnapshot {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var pendingCnt, settledCnt, rejectedCnt, returnedCnt, partReturnedCnt int
	for _, uetr := range r.transferOrder {
		rec := r.transfers[uetr]
		switch rec.State {
		case InstantStatePending:
			pendingCnt++
		case InstantStateSettled:
			settledCnt++
		case InstantStateRejected:
			rejectedCnt++
		case InstantStateReturned:
			returnedCnt++
		case InstantStatePartiallyReturned:
			returnedCnt++
			partReturnedCnt++
		}
	}

	reserve := r.gl.Balance(r.cfg.PrefundedReserveAccount)
	avail := reserve - r.inFlightHoldMinor
	if avail < 0 {
		avail = 0
	}
	netVol := (r.outboundSettledMinor + r.inboundSettledMinor) - r.returnedVolumeMinor

	tbOK := false
	if tb, err := r.gl.TrialBalance(r.cfg.Currency); err == nil && tb != nil {
		tbOK = tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor && tb.TotalGrossDebitMinor == tb.TotalGrossCreditMinor
	}

	return InstantRailSnapshot{
		Network:                 r.cfg.Network,
		Currency:                r.cfg.Currency,
		PendingCount:            pendingCnt,
		SettledCount:            settledCnt,
		RejectedCount:           rejectedCnt,
		ReturnedCount:           returnedCnt,
		PartiallyReturnedCount:  partReturnedCnt,
		PrefundedReserveMinor:   reserve,
		InFlightHoldMinor:       r.inFlightHoldMinor,
		AvailableLiquidityMinor: avail,
		OutboundSettledMinor:    r.outboundSettledMinor,
		InboundSettledMinor:     r.inboundSettledMinor,
		ReturnedVolumeMinor:     r.returnedVolumeMinor,
		NetSettledVolumeMinor:   netVol,
		TrialBalanceOK:          tbOK,
	}
}
