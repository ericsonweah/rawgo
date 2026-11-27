package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. ISO 20022 camt.053.001.08 Nostro Codec & camt.054.001.08 Notification Codec
// ============================================================================

const (
	// ISO20022Camt054Namespace is the canonical ISO 20022 BankToCustomerDebitCreditNotificationV08 XML namespace.
	ISO20022Camt054Namespace = "urn:iso:std:iso:20022:tech:xsd:camt.054.001.08"
)

var (
	// ErrNostroReconcileConflict indicates a camt.053 statement ID was re-reconciled with mutated parameters.
	ErrNostroReconcileConflict = errors.New("ledger: Nostro statement reconciliation idempotency conflict")
	// ErrCamt054Conflict indicates an intraday camt.054 notification or entry was re-ingested with conflicting fields.
	ErrCamt054Conflict = errors.New("ledger: camt.054 notification idempotency conflict")
	// ErrInvalidLiquiditySimulation indicates malformed window bounds, currency, haircut/stress parameters, or cashflows.
	ErrInvalidLiquiditySimulation = errors.New("ledger: invalid BCBS 248 intraday liquidity stress simulation request")
)

// parseNonNegativeMinorAmountExactScale parses an unsigned ISO 20022 decimal string (>= 0, e.g. OPBD/CLBD balances)
// and strictly enforces that its fractional digit count matches CurrencyMinorDigits(currency).
func parseNonNegativeMinorAmountExactScale(raw string, currency string, fieldName string) (int64, error) {
	digits, err := CurrencyMinorDigits(currency)
	if err != nil {
		return 0, fmt.Errorf("%w: %s: %w", ErrInvalidISO20022, fieldName, err)
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("%w: empty %s", ErrInvalidISO20022, fieldName)
	}
	if s[0] == '-' || s[0] == '+' {
		return 0, fmt.Errorf("%w: signed amount %q not allowed in %s", ErrInvalidISO20022, raw, fieldName)
	}

	dot := strings.IndexByte(s, '.')
	if digits == 0 {
		if dot >= 0 {
			return 0, fmt.Errorf("%w: %s (%q) must have 0 decimal places for %s",
				ErrInvalidISO20022, fieldName, raw, currency)
		}
	} else {
		if dot < 0 {
			return 0, fmt.Errorf("%w: %s (%q) must have exactly %d decimal places for %s",
				ErrInvalidISO20022, fieldName, raw, digits, currency)
		}
		frac := s[dot+1:]
		if strings.IndexByte(frac, '.') >= 0 || len(frac) != digits {
			return 0, fmt.Errorf("%w: %s (%q) fractional digits %d != %d required for %s",
				ErrInvalidISO20022, fieldName, raw, len(frac), digits, currency)
		}
	}

	minor, err := ParseMinorAmount(s, currency)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", fieldName, err)
	}
	if minor < 0 {
		return 0, fmt.Errorf("%w: %s (%q) must be >= 0", ErrInvalidISO20022, fieldName, raw)
	}
	return minor, nil
}

func formatDateChoice(t time.Time, fallback time.Time) xmlCamt053DateChoice {
	effective := t
	if effective.IsZero() {
		effective = fallback
	}
	u := effective.UTC()
	if u.Hour() == 0 && u.Minute() == 0 && u.Second() == 0 && u.Nanosecond() == 0 {
		return xmlCamt053DateChoice{Dt: u.Format("2006-01-02")}
	}
	return xmlCamt053DateChoice{DtTm: formatRFC3339UTC(u)}
}

func formatSignedBalanceToAmtInd(signedMinor int64, currency string) (amtStr string, ind string, err error) {
	if signedMinor == math.MinInt64 {
		return "", "", ErrArithmeticOverflow
	}
	if signedMinor >= 0 {
		s, err := FormatMinorAmount(signedMinor, currency)
		if err != nil {
			return "", "", err
		}
		return s, "CRDT", nil
	}
	s, err := FormatMinorAmount(-signedMinor, currency)
	if err != nil {
		return "", "", err
	}
	return s, "DBIT", nil
}

func normalizeEntryAmountAndDirection(amountMinor int64, cdtDbtInd string, signedAmountMinor int64, fieldPrefix string) (absMinor int64, ind string, signed int64, err error) {
	ind = strings.ToUpper(strings.TrimSpace(cdtDbtInd))
	if ind == "" && signedAmountMinor != 0 {
		if signedAmountMinor == math.MinInt64 {
			return 0, "", 0, ErrArithmeticOverflow
		}
		if signedAmountMinor > 0 {
			ind = "CRDT"
			if amountMinor == 0 {
				amountMinor = signedAmountMinor
			}
		} else {
			ind = "DBIT"
			if amountMinor == 0 {
				amountMinor = -signedAmountMinor
			}
		}
	}
	if ind != "CRDT" && ind != "DBIT" {
		return 0, "", 0, fmt.Errorf("%w: %s invalid CdtDbtInd %q (expected CRDT or DBIT)",
			ErrInvalidISO20022, fieldPrefix, cdtDbtInd)
	}
	if amountMinor <= 0 {
		return 0, "", 0, fmt.Errorf("%w: %s AmountMinor (%d) must be > 0",
			ErrInvalidISO20022, fieldPrefix, amountMinor)
	}
	signed, err = applySignedInd(amountMinor, ind)
	if err != nil {
		return 0, "", 0, err
	}
	if signedAmountMinor != 0 && signedAmountMinor != signed {
		return 0, "", 0, fmt.Errorf("%w: %s SignedAmountMinor (%d) contradicts AmountMinor (%d) with %s",
			ErrInvalidISO20022, fieldPrefix, signedAmountMinor, amountMinor, ind)
	}
	return amountMinor, ind, signed, nil
}

// Camt053Message represents a complete ISO 20022 camt.053.001.08 BankToCustomerStatementV08 document
// supporting customer IBANs as well as correspondent Nostro Othr/Id accounts, Svcr BICFI, and UETRs.
type Camt053Message struct {
	MessageID        string             `json:"message_id"`
	CreationDateTime time.Time          `json:"creation_date_time"`
	Statements       []Camt053Statement `json:"statements"`
}

// EncodeISO20022Camt053 validates all currencies (0/2/3-decimal ISO 4217), IBAN or Nostro Othr/Id accounts,
// optional Svcr/RltdAgts BICFIs, RFC 4122 UUIDv4 UETRs, and OPBD + Sum(BookedSignedEntries) == CLBD conservation,
// and emits canonical ISO 20022 camt.053.001.08 UTF-8 XML.
func EncodeISO20022Camt053(msg *Camt053Message) ([]byte, error) {
	if msg == nil {
		return nil, fmt.Errorf("%w: nil Camt053Message", ErrInvalidISO20022)
	}
	msgID := strings.TrimSpace(msg.MessageID)
	if msgID == "" {
		return nil, fmt.Errorf("%w: camt.053 GrpHdr.MsgId is required", ErrInvalidISO20022)
	}
	if len(msg.Statements) == 0 {
		return nil, fmt.Errorf("%w: camt.053 requires at least one Stmt", ErrInvalidISO20022)
	}

	creTime := msg.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}

	xmlStmts := make([]xmlCamt053Stmt, 0, len(msg.Statements))
	for sIdx, stmt := range msg.Statements {
		stmtID := strings.TrimSpace(stmt.StatementID)
		if stmtID == "" {
			return nil, fmt.Errorf("%w: Stmt[%d].Id is required", ErrInvalidISO20022, sIdx)
		}
		cur := strings.ToUpper(strings.TrimSpace(stmt.Currency))
		if _, err := CurrencyMinorDigits(cur); err != nil {
			return nil, fmt.Errorf("%w: Stmt[%d].Currency: %w", ErrInvalidISO20022, sIdx, err)
		}

		iban, otherID, err := validateAccountChoice(
			stmt.AccountIBAN,
			stmt.AccountOtherID,
			fmt.Sprintf("Stmt[%d].Acct", sIdx),
		)
		if err != nil {
			return nil, err
		}

		var svcr *xmlPain001Agent
		if svcrBIC := strings.TrimSpace(stmt.ServicerBIC); svcrBIC != "" {
			if err := ValidateBICFI(svcrBIC); err != nil {
				return nil, fmt.Errorf("%w: Stmt[%d].ServicerBIC: %w", ErrInvalidISO20022, sIdx, err)
			}
			svcr = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: svcrBIC}}
		}

		stmtCre := stmt.CreationDateTime
		if stmtCre.IsZero() {
			stmtCre = creTime
		}

		openAmtStr, openInd, err := formatSignedBalanceToAmtInd(stmt.OpeningBalanceMinor, cur)
		if err != nil {
			return nil, err
		}
		closeAmtStr, closeInd, err := formatSignedBalanceToAmtInd(stmt.ClosingBalanceMinor, cur)
		if err != nil {
			return nil, err
		}

		var acctID xmlCamt053AcctID
		if iban != "" {
			acctID = xmlCamt053AcctID{IBAN: iban}
		} else {
			acctID = xmlCamt053AcctID{Othr: &xmlPacsAcctOthr{Id: otherID}}
		}

		xmlEntries := make([]xmlCamt053Ntry, 0, len(stmt.Entries))
		var netBookedMinor int64

		for eIdx, e := range stmt.Entries {
			fieldPrefix := fmt.Sprintf("Stmt[%d].Entries[%d]", sIdx, eIdx)
			eCur := strings.ToUpper(strings.TrimSpace(e.Currency))
			if eCur == "" {
				eCur = cur
			}
			if eCur != cur {
				return nil, fmt.Errorf("%w: %s currency %s != statement currency %s",
					ErrInvalidISO20022, fieldPrefix, eCur, cur)
			}

			absMinor, ind, signedMinor, err := normalizeEntryAmountAndDirection(
				e.AmountMinor,
				e.CreditDebitInd,
				e.SignedAmountMinor,
				fieldPrefix,
			)
			if err != nil {
				return nil, err
			}
			amtStr, err := FormatMinorAmount(absMinor, cur)
			if err != nil {
				return nil, err
			}

			sts := strings.ToUpper(strings.TrimSpace(e.Status))
			if sts == "" {
				sts = "BOOK"
			}
			if sts != "BOOK" && sts != "PDNG" && sts != "INFO" {
				return nil, fmt.Errorf("%w: %s unsupported status %q", ErrInvalidISO20022, fieldPrefix, sts)
			}

			uetr := strings.TrimSpace(e.UETR)
			if uetr != "" {
				if err := ValidateUETR(uetr); err != nil {
					return nil, fmt.Errorf("%w: %s.UETR: %w", ErrInvalidISO20022, fieldPrefix, err)
				}
			}

			var rltdAgts *xmlCamt053RltdAgts
			dbtrBIC := strings.TrimSpace(e.DebtorAgentBIC)
			cdtrBIC := strings.TrimSpace(e.CreditorAgentBIC)
			if dbtrBIC != "" || cdtrBIC != "" {
				rltdAgts = &xmlCamt053RltdAgts{}
				if dbtrBIC != "" {
					if err := ValidateBICFI(dbtrBIC); err != nil {
						return nil, fmt.Errorf("%w: %s.DebtorAgentBIC: %w", ErrInvalidISO20022, fieldPrefix, err)
					}
					rltdAgts.DbtrAgt = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: dbtrBIC}}
				}
				if cdtrBIC != "" {
					if err := ValidateBICFI(cdtrBIC); err != nil {
						return nil, fmt.Errorf("%w: %s.CreditorAgentBIC: %w", ErrInvalidISO20022, fieldPrefix, err)
					}
					rltdAgts.CdtrAgt = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: cdtrBIC}}
				}
			}

			if sts == "BOOK" {
				nextNet, ok := safeAddInt64(netBookedMinor, signedMinor)
				if !ok {
					return nil, ErrArithmeticOverflow
				}
				netBookedMinor = nextNet
			}

			var rtrInf *xmlCamt053RtrInf
			if rtr := strings.TrimSpace(e.ReturnReasonCode); rtr != "" {
				rtrInf = &xmlCamt053RtrInf{Rsn: xmlCamt053CdOrPrtry{Cd: rtr}}
			}
			var rmtInf *xmlPain001RmtInf
			if ustrd := strings.TrimSpace(e.UnstructuredInfo); ustrd != "" {
				rmtInf = &xmlPain001RmtInf{Ustrd: ustrd}
			}

			refs := xmlCamt053Refs{
				AcctSvcrRef: strings.TrimSpace(e.AcctSvcrRef),
				InstrId:     strings.TrimSpace(e.InstructionID),
				EndToEndId:  strings.TrimSpace(e.EndToEndID),
				TxId:        strings.TrimSpace(e.TxID),
				UETR:        uetr,
			}
			var ntryDtls []xmlCamt053NtryDtls
			if refs != (xmlCamt053Refs{}) || rltdAgts != nil || rtrInf != nil || rmtInf != nil {
				ntryDtls = []xmlCamt053NtryDtls{{
					TxDtls: []xmlCamt053TxDtls{{
						Refs:     refs,
						RltdAgts: rltdAgts,
						RtrInf:   rtrInf,
						RmtInf:   rmtInf,
					}},
				}}
			}

			xmlEntries = append(xmlEntries, xmlCamt053Ntry{
				NtryRef:     strings.TrimSpace(e.EntryRef),
				Amt:         xmlPain001InstdAmt{Ccy: cur, Value: amtStr},
				CdtDbtInd:   ind,
				Sts:         xmlCamt053Status{Cd: sts},
				BookgDt:     formatDateChoice(e.BookingDate, stmtCre),
				ValDt:       formatDateChoice(e.ValueDate, stmtCre),
				AcctSvcrRef: strings.TrimSpace(e.AcctSvcrRef),
				NtryDtls:    ntryDtls,
			})
		}

		expectedClosing, ok := safeAddInt64(stmt.OpeningBalanceMinor, netBookedMinor)
		if !ok {
			return nil, ErrArithmeticOverflow
		}
		if expectedClosing != stmt.ClosingBalanceMinor {
			return nil, fmt.Errorf("%w: Stmt[%d] balance conservation failed: opening(%d) + net_booked(%d) == %d != closing(%d)",
				ErrInvalidISO20022, sIdx, stmt.OpeningBalanceMinor, netBookedMinor, expectedClosing, stmt.ClosingBalanceMinor)
		}
		if stmt.NetEntriesMinor != 0 && stmt.NetEntriesMinor != netBookedMinor {
			return nil, fmt.Errorf("%w: Stmt[%d] NetEntriesMinor (%d) != computed booked sum (%d)",
				ErrInvalidISO20022, sIdx, stmt.NetEntriesMinor, netBookedMinor)
		}

		xmlStmts = append(xmlStmts, xmlCamt053Stmt{
			Id:      stmtID,
			CreDtTm: formatRFC3339UTC(stmtCre),
			Acct: xmlCamt053Acct{
				Id:   acctID,
				Ccy:  cur,
				Svcr: svcr,
			},
			Bal: []xmlCamt053Bal{
				{
					Tp:        xmlCamt053BalTp{CdOrPrtry: xmlCamt053CdOrPrtry{Cd: "OPBD"}},
					Amt:       xmlPain001InstdAmt{Ccy: cur, Value: openAmtStr},
					CdtDbtInd: openInd,
					Dt:        formatDateChoice(stmt.OpeningBalanceDate, stmtCre),
				},
				{
					Tp:        xmlCamt053BalTp{CdOrPrtry: xmlCamt053CdOrPrtry{Cd: "CLBD"}},
					Amt:       xmlPain001InstdAmt{Ccy: cur, Value: closeAmtStr},
					CdtDbtInd: closeInd,
					Dt:        formatDateChoice(stmt.ClosingBalanceDate, stmtCre),
				},
			},
			Ntry: xmlEntries,
		})
	}

	doc := xmlCamt053Document{
		Xmlns: ISO20022Camt053Namespace,
		BkToCstmrStmt: xmlCamt053Root{
			GrpHdr: &xmlCamt053GrpHdr{
				MsgId:   msgID,
				CreDtTm: formatRFC3339UTC(creTime),
			},
			Stmt: xmlStmts,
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

// ParseISO20022Camt053Message parses and strictly validates a complete ISO 20022 camt.053.001.08 XML document,
// enforcing GrpHdr, exact ISO 4217 currency scales (0/2/3 decimals), IBAN or Othr/Id account choice,
// optional Svcr/RltdAgts BICFIs, optional RFC 4122 UUIDv4 UETRs, and OPBD + Sum(BookedSigned) == CLBD conservation.
func ParseISO20022Camt053Message(xmlBytes []byte) (*Camt053Message, error) {
	var doc xmlCamt053Document
	if err := xml.Unmarshal(xmlBytes, &doc); err != nil {
		return nil, fmt.Errorf("%w: camt.053 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Local != "Document" || doc.XMLName.Space != ISO20022Camt053Namespace {
		return nil, fmt.Errorf("%w: unexpected camt.053 namespace %q (expected %q)",
			ErrInvalidISO20022, doc.XMLName.Space, ISO20022Camt053Namespace)
	}
	if doc.BkToCstmrStmt.GrpHdr == nil {
		return nil, fmt.Errorf("%w: missing camt.053 GrpHdr", ErrInvalidISO20022)
	}
	msgID := strings.TrimSpace(doc.BkToCstmrStmt.GrpHdr.MsgId)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing camt.053 GrpHdr.MsgId", ErrInvalidISO20022)
	}
	creDt, err := parseRFC3339Strict(doc.BkToCstmrStmt.GrpHdr.CreDtTm, "GrpHdr.CreDtTm")
	if err != nil {
		return nil, err
	}
	if len(doc.BkToCstmrStmt.Stmt) == 0 {
		return nil, fmt.Errorf("%w: camt.053 requires at least one Stmt", ErrInvalidISO20022)
	}

	stmts := make([]Camt053Statement, 0, len(doc.BkToCstmrStmt.Stmt))
	for _, rawStmt := range doc.BkToCstmrStmt.Stmt {
		parsedStmt, err := parseXMLCamt053Stmt(rawStmt, true)
		if err != nil {
			return nil, err
		}
		if parsedStmt.CreationDateTime.IsZero() {
			parsedStmt.CreationDateTime = creDt
		}
		stmts = append(stmts, *parsedStmt)
	}

	return &Camt053Message{
		MessageID:        msgID,
		CreationDateTime: creDt,
		Statements:       stmts,
	}, nil
}

// Camt054Entry represents a single <Ntry> inside an ISO 20022 camt.054.001.08 BankToCustomerDebitCreditNotification.
type Camt054Entry struct {
	EntryRef          string    `json:"entry_ref"`
	Currency          string    `json:"currency"`
	AmountMinor       int64     `json:"amount_minor"`
	CreditDebitInd    string    `json:"credit_debit_ind"`    // "CRDT" or "DBIT"
	SignedAmountMinor int64     `json:"signed_amount_minor"` // +AmountMinor for CRDT, -AmountMinor for DBIT
	Status            string    `json:"status"`              // "BOOK" or "PDNG"
	BookingDate       time.Time `json:"booking_date,omitempty"`
	ValueDate         time.Time `json:"value_date,omitempty"`
	AcctSvcrRef       string    `json:"acct_svcr_ref,omitempty"`
	InstructionID     string    `json:"instruction_id,omitempty"`
	EndToEndID        string    `json:"end_to_end_id,omitempty"`
	TxID              string    `json:"tx_id,omitempty"`
	UETR              string    `json:"uetr,omitempty"`
	DebtorAgentBIC    string    `json:"debtor_agent_bic,omitempty"`
	CreditorAgentBIC  string    `json:"creditor_agent_bic,omitempty"`
	RemittanceUstrd   string    `json:"remittance_ustrd,omitempty"`
}

// Camt054Notification represents an ISO 20022 camt.054.001.08 BankToCustomerDebitCreditNotificationV08 document.
type Camt054Notification struct {
	MessageID        string         `json:"message_id"`
	CreationDateTime time.Time      `json:"creation_date_time"`
	NotificationID   string         `json:"notification_id"`
	AccountIBAN      string         `json:"account_iban,omitempty"`
	AccountOtherID   string         `json:"account_other_id,omitempty"`
	Currency         string         `json:"currency"`
	ServicerBIC      string         `json:"servicer_bic,omitempty"`
	Entries          []Camt054Entry `json:"entries"`
}

type xmlCamt054Document struct {
	XMLName               xml.Name       `xml:"Document"`
	Xmlns                 string         `xml:"xmlns,attr"`
	BkToCstmrDbtCdtNtfctn xmlCamt054Root `xml:"BkToCstmrDbtCdtNtfctn"`
}

type xmlCamt054Root struct {
	GrpHdr xmlCamt053GrpHdr   `xml:"GrpHdr"`
	Ntfctn []xmlCamt054Ntfctn `xml:"Ntfctn"`
}

type xmlCamt054Ntfctn struct {
	Id      string           `xml:"Id"`
	CreDtTm string           `xml:"CreDtTm,omitempty"`
	Acct    xmlCamt053Acct   `xml:"Acct"`
	Ntry    []xmlCamt053Ntry `xml:"Ntry"`
}

// EncodeISO20022Camt054 validates MsgId, CreDtTm, Ntfctn/Id, Acct (IBAN or Othr/Id + Ccy + optional Svcr BICFI),
// and one or more <Ntry> elements (exact ISO 4217 decimal scale, CRDT/DBIT, BOOK/PDNG, UETR, RltdAgts BICFIs),
// and emits canonical ISO 20022 camt.054.001.08 UTF-8 XML.
func EncodeISO20022Camt054(ntf *Camt054Notification) ([]byte, error) {
	if ntf == nil {
		return nil, fmt.Errorf("%w: nil Camt054Notification", ErrInvalidISO20022)
	}
	msgID := strings.TrimSpace(ntf.MessageID)
	if msgID == "" {
		return nil, fmt.Errorf("%w: camt.054 GrpHdr.MsgId is required", ErrInvalidISO20022)
	}
	ntfID := strings.TrimSpace(ntf.NotificationID)
	if ntfID == "" {
		return nil, fmt.Errorf("%w: camt.054 Ntfctn.Id is required", ErrInvalidISO20022)
	}
	if len(ntf.Entries) == 0 {
		return nil, fmt.Errorf("%w: camt.054 requires at least one Ntry", ErrInvalidISO20022)
	}

	cur := strings.ToUpper(strings.TrimSpace(ntf.Currency))
	if cur == "" {
		cur = strings.ToUpper(strings.TrimSpace(ntf.Entries[0].Currency))
	}
	if _, err := CurrencyMinorDigits(cur); err != nil {
		return nil, fmt.Errorf("%w: camt.054 Acct.Ccy: %w", ErrInvalidISO20022, err)
	}

	iban, otherID, err := validateAccountChoice(ntf.AccountIBAN, ntf.AccountOtherID, "camt.054 Ntfctn.Acct")
	if err != nil {
		return nil, err
	}

	var svcr *xmlPain001Agent
	if svcrBIC := strings.TrimSpace(ntf.ServicerBIC); svcrBIC != "" {
		if err := ValidateBICFI(svcrBIC); err != nil {
			return nil, fmt.Errorf("%w: camt.054 ServicerBIC: %w", ErrInvalidISO20022, err)
		}
		svcr = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: svcrBIC}}
	}

	creTime := ntf.CreationDateTime
	if creTime.IsZero() {
		creTime = time.Now().UTC()
	}

	var acctID xmlCamt053AcctID
	if iban != "" {
		acctID = xmlCamt053AcctID{IBAN: iban}
	} else {
		acctID = xmlCamt053AcctID{Othr: &xmlPacsAcctOthr{Id: otherID}}
	}

	xmlEntries := make([]xmlCamt053Ntry, 0, len(ntf.Entries))
	for i, e := range ntf.Entries {
		fieldPrefix := fmt.Sprintf("camt.054 Ntry[%d]", i)
		ref := strings.TrimSpace(e.EntryRef)
		if ref == "" {
			return nil, fmt.Errorf("%w: %s NtryRef is required", ErrInvalidISO20022, fieldPrefix)
		}
		eCur := strings.ToUpper(strings.TrimSpace(e.Currency))
		if eCur == "" {
			eCur = cur
		}
		if eCur != cur {
			return nil, fmt.Errorf("%w: %s currency %s != notification currency %s",
				ErrInvalidISO20022, fieldPrefix, eCur, cur)
		}

		absMinor, ind, _, err := normalizeEntryAmountAndDirection(
			e.AmountMinor,
			e.CreditDebitInd,
			e.SignedAmountMinor,
			fieldPrefix,
		)
		if err != nil {
			return nil, err
		}
		amtStr, err := FormatMinorAmount(absMinor, cur)
		if err != nil {
			return nil, err
		}

		sts := strings.ToUpper(strings.TrimSpace(e.Status))
		if sts == "" {
			sts = "BOOK"
		}
		if sts != "BOOK" && sts != "PDNG" {
			return nil, fmt.Errorf("%w: %s invalid status %q (expected BOOK or PDNG)",
				ErrInvalidISO20022, fieldPrefix, sts)
		}

		uetr := strings.TrimSpace(e.UETR)
		if uetr != "" {
			if err := ValidateUETR(uetr); err != nil {
				return nil, fmt.Errorf("%w: %s.UETR: %w", ErrInvalidISO20022, fieldPrefix, err)
			}
		}

		var rltdAgts *xmlCamt053RltdAgts
		dbtrBIC := strings.TrimSpace(e.DebtorAgentBIC)
		cdtrBIC := strings.TrimSpace(e.CreditorAgentBIC)
		if dbtrBIC != "" || cdtrBIC != "" {
			rltdAgts = &xmlCamt053RltdAgts{}
			if dbtrBIC != "" {
				if err := ValidateBICFI(dbtrBIC); err != nil {
					return nil, fmt.Errorf("%w: %s.DebtorAgentBIC: %w", ErrInvalidISO20022, fieldPrefix, err)
				}
				rltdAgts.DbtrAgt = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: dbtrBIC}}
			}
			if cdtrBIC != "" {
				if err := ValidateBICFI(cdtrBIC); err != nil {
					return nil, fmt.Errorf("%w: %s.CreditorAgentBIC: %w", ErrInvalidISO20022, fieldPrefix, err)
				}
				rltdAgts.CdtrAgt = &xmlPain001Agent{FinInstnId: xmlPain001FinInstnID{BICFI: cdtrBIC}}
			}
		}

		var rmt *xmlPain001RmtInf
		if u := strings.TrimSpace(e.RemittanceUstrd); u != "" {
			rmt = &xmlPain001RmtInf{Ustrd: u}
		}

		refs := xmlCamt053Refs{
			AcctSvcrRef: strings.TrimSpace(e.AcctSvcrRef),
			InstrId:     strings.TrimSpace(e.InstructionID),
			EndToEndId:  strings.TrimSpace(e.EndToEndID),
			TxId:        strings.TrimSpace(e.TxID),
			UETR:        uetr,
		}
		var ntryDtls []xmlCamt053NtryDtls
		if refs != (xmlCamt053Refs{}) || rltdAgts != nil || rmt != nil {
			ntryDtls = []xmlCamt053NtryDtls{{
				TxDtls: []xmlCamt053TxDtls{{
					Refs:     refs,
					RltdAgts: rltdAgts,
					RmtInf:   rmt,
				}},
			}}
		}

		xmlEntries = append(xmlEntries, xmlCamt053Ntry{
			NtryRef:     ref,
			Amt:         xmlPain001InstdAmt{Ccy: cur, Value: amtStr},
			CdtDbtInd:   ind,
			Sts:         xmlCamt053Status{Cd: sts},
			BookgDt:     formatDateChoice(e.BookingDate, creTime),
			ValDt:       formatDateChoice(e.ValueDate, creTime),
			AcctSvcrRef: strings.TrimSpace(e.AcctSvcrRef),
			NtryDtls:    ntryDtls,
		})
	}

	creStr := formatRFC3339UTC(creTime)
	doc := xmlCamt054Document{
		Xmlns: ISO20022Camt054Namespace,
		BkToCstmrDbtCdtNtfctn: xmlCamt054Root{
			GrpHdr: xmlCamt053GrpHdr{
				MsgId:   msgID,
				CreDtTm: creStr,
			},
			Ntfctn: []xmlCamt054Ntfctn{{
				Id:      ntfID,
				CreDtTm: creStr,
				Acct: xmlCamt053Acct{
					Id:   acctID,
					Ccy:  cur,
					Svcr: svcr,
				},
				Ntry: xmlEntries,
			}},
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

// ParseISO20022Camt054 parses and strictly validates an ISO 20022 camt.054.001.08 XML document,
// enforcing namespace, GrpHdr, Ntfctn/Id, Acct (IBAN or Othr/Id + Ccy + optional Svcr BICFI),
// exact ISO 4217 currency decimal precision, CRDT/DBIT, BOOK/PDNG, UETR, and RltdAgts BICFIs.
func ParseISO20022Camt054(xmlBytes []byte) (*Camt054Notification, error) {
	var doc xmlCamt054Document
	if err := xml.Unmarshal(xmlBytes, &doc); err != nil {
		return nil, fmt.Errorf("%w: camt.054 xml decode error: %v", ErrInvalidISO20022, err)
	}
	if doc.XMLName.Local != "Document" || doc.XMLName.Space != ISO20022Camt054Namespace {
		return nil, fmt.Errorf("%w: unexpected camt.054 namespace %q (expected %q)",
			ErrInvalidISO20022, doc.XMLName.Space, ISO20022Camt054Namespace)
	}

	msgID := strings.TrimSpace(doc.BkToCstmrDbtCdtNtfctn.GrpHdr.MsgId)
	if msgID == "" {
		return nil, fmt.Errorf("%w: missing camt.054 GrpHdr.MsgId", ErrInvalidISO20022)
	}
	creDt, err := parseRFC3339Strict(doc.BkToCstmrDbtCdtNtfctn.GrpHdr.CreDtTm, "GrpHdr.CreDtTm")
	if err != nil {
		return nil, err
	}
	if len(doc.BkToCstmrDbtCdtNtfctn.Ntfctn) == 0 {
		return nil, fmt.Errorf("%w: missing camt.054 Ntfctn", ErrInvalidISO20022)
	}

	rawNtf := doc.BkToCstmrDbtCdtNtfctn.Ntfctn[0]
	ntfID := strings.TrimSpace(rawNtf.Id)
	if ntfID == "" {
		return nil, fmt.Errorf("%w: missing camt.054 Ntfctn.Id", ErrInvalidISO20022)
	}

	var rawOther string
	if rawNtf.Acct.Id.Othr != nil {
		rawOther = rawNtf.Acct.Id.Othr.Id
	}
	iban, otherID, err := validateAccountChoice(rawNtf.Acct.Id.IBAN, rawOther, "Ntfctn.Acct")
	if err != nil {
		return nil, err
	}

	cur := strings.ToUpper(strings.TrimSpace(rawNtf.Acct.Ccy))
	if _, err := CurrencyMinorDigits(cur); err != nil {
		return nil, fmt.Errorf("%w: Ntfctn.Acct.Ccy: %w", ErrInvalidISO20022, err)
	}

	var svcrBIC string
	if rawNtf.Acct.Svcr != nil {
		svcrBIC = strings.TrimSpace(rawNtf.Acct.Svcr.FinInstnId.BICFI)
		if svcrBIC != "" {
			if err := ValidateBICFI(svcrBIC); err != nil {
				return nil, fmt.Errorf("%w: Ntfctn.Acct.Svcr.BICFI: %w", ErrInvalidISO20022, err)
			}
		}
	}

	if len(rawNtf.Ntry) == 0 {
		return nil, fmt.Errorf("%w: camt.054 Ntfctn requires at least one Ntry", ErrInvalidISO20022)
	}

	entries := make([]Camt054Entry, 0, len(rawNtf.Ntry))
	for i, n := range rawNtf.Ntry {
		ref := strings.TrimSpace(n.NtryRef)
		if ref == "" {
			return nil, fmt.Errorf("%w: camt.054 Ntry[%d] missing NtryRef", ErrInvalidISO20022, i)
		}
		eCur := strings.ToUpper(strings.TrimSpace(n.Amt.Ccy))
		if eCur != cur {
			return nil, fmt.Errorf("%w: camt.054 Ntry[%d] currency %s != notification currency %s",
				ErrInvalidISO20022, i, eCur, cur)
		}
		amtMinor, err := parseStrictMinorAmountExactScale(n.Amt.Value, cur, fmt.Sprintf("Ntry[%d].Amt", i))
		if err != nil {
			return nil, err
		}
		ind := strings.ToUpper(strings.TrimSpace(n.CdtDbtInd))
		signed, err := applySignedInd(amtMinor, ind)
		if err != nil {
			return nil, err
		}
		sts := strings.ToUpper(n.Sts.code())
		if sts != "BOOK" && sts != "PDNG" {
			return nil, fmt.Errorf("%w: camt.054 Ntry[%d] invalid status %q (expected BOOK or PDNG)",
				ErrInvalidISO20022, i, sts)
		}

		bookDt, err := parseISO20022DateOrTime(n.BookgDt)
		if err != nil {
			return nil, fmt.Errorf("%w: camt.054 Ntry[%d] invalid BookgDt: %v", ErrInvalidISO20022, i, err)
		}
		valDt, err := parseISO20022DateOrTime(n.ValDt)
		if err != nil {
			return nil, fmt.Errorf("%w: camt.054 Ntry[%d] invalid ValDt: %v", ErrInvalidISO20022, i, err)
		}

		var instrID, e2e, txID, uetr, svcrRef, dbtrBIC, cdtrBIC, ustrd string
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
						return nil, fmt.Errorf("%w: camt.054 Ntry[%d] UETR: %w", ErrInvalidISO20022, i, err)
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
								return nil, fmt.Errorf("%w: camt.054 Ntry[%d] DbtrAgt.BICFI: %w", ErrInvalidISO20022, i, err)
							}
							dbtrBIC = b
						}
					}
					if td.RltdAgts.CdtrAgt != nil {
						if b := strings.TrimSpace(td.RltdAgts.CdtrAgt.FinInstnId.BICFI); b != "" && cdtrBIC == "" {
							if err := ValidateBICFI(b); err != nil {
								return nil, fmt.Errorf("%w: camt.054 Ntry[%d] CdtrAgt.BICFI: %w", ErrInvalidISO20022, i, err)
							}
							cdtrBIC = b
						}
					}
				}
				if ustrd == "" && td.RmtInf != nil && strings.TrimSpace(td.RmtInf.Ustrd) != "" {
					ustrd = strings.TrimSpace(td.RmtInf.Ustrd)
				}
			}
		}

		entries = append(entries, Camt054Entry{
			EntryRef:          ref,
			Currency:          cur,
			AmountMinor:       amtMinor,
			CreditDebitInd:    ind,
			SignedAmountMinor: signed,
			Status:            sts,
			BookingDate:       bookDt,
			ValueDate:         valDt,
			AcctSvcrRef:       svcrRef,
			InstructionID:     instrID,
			EndToEndID:        e2e,
			TxID:              txID,
			UETR:              uetr,
			DebtorAgentBIC:    dbtrBIC,
			CreditorAgentBIC:  cdtrBIC,
			RemittanceUstrd:   ustrd,
		})
	}

	return &Camt054Notification{
		MessageID:        msgID,
		CreationDateTime: creDt,
		NotificationID:   ntfID,
		AccountIBAN:      iban,
		AccountOtherID:   otherID,
		Currency:         cur,
		ServicerBIC:      svcrBIC,
		Entries:          entries,
	}, nil
}

// ============================================================================
// 2. Automated Nostro/Vostro Statement Reconciliation & camt.054 Ingestion
// ============================================================================
//
// Nostro Mirror Polarity Convention:
//   - On the correspondent bank's books, our Nostro account is their Vostro deposit LIABILITY.
//     Therefore, an increase in our correspondent balance is reported on camt.053 / camt.054 as
//     CdtDbtInd == "CRDT" (BankSignedMinor = +AmountMinor > 0), and a decrease is reported as
//     CdtDbtInd == "DBIT" (BankSignedMinor = -AmountMinor < 0).
//   - On our FXTreasuryDesk subledger, FXNostroReserveAccountID(ccy) is an AccountAsset (Debit-normal).
//     Therefore, an increase in our Nostro asset is posted as EntryDebit (+AmountMinor normal delta),
//     and a decrease in our Nostro asset is posted as EntryCredit (-AmountMinor normal delta).
//   - Consequently, under exact mirror accounting:
//       Bank "CRDT" (+AmountMinor) <==> Ledger Nostro Asset "DEBIT"  (LedgerNostroDeltaMinor = +AmountMinor)
//       Bank "DBIT" (-AmountMinor) <==> Ledger Nostro Asset "CREDIT" (LedgerNostroDeltaMinor = -AmountMinor)
//     and any reference-matched pair with BankSignedMinor - LedgerNostroDeltaMinor != 0 is classified
//     as ReconcileAmountBreak (capturing both fee-deducted amount breaks and inverted-direction breaks).

// FXNostroSuspenseAccountID returns the canonical Chart-of-Accounts ID for a currency's Nostro Reconciliation Suspense account.
func FXNostroSuspenseAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":nostro_suspense"
}

// FXCorrespondentFeeAccountID returns the canonical Chart-of-Accounts ID for a currency's Correspondent Fee expense account.
func FXCorrespondentFeeAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":correspondent_fee_expense"
}

// FXCorrespondentInterestAccountID returns the canonical Chart-of-Accounts ID for a currency's Correspondent Interest revenue account.
func FXCorrespondentInterestAccountID(currency string) string {
	return "fx:" + strings.ToLower(strings.TrimSpace(currency)) + ":correspondent_interest_income"
}

// NostroReconcileStatus classifies each bank or ledger Nostro item during camt.053 reconciliation.
type NostroReconcileStatus string

const (
	// ReconcileMatched indicates a bank BOOK entry matched a ledger Nostro posting by UETR/EndToEndID/Reference with zero delta.
	ReconcileMatched NostroReconcileStatus = "MATCHED"
	// ReconcileAmountBreak indicates a reference-matched Nostro item where BankSignedMinor - LedgerNostroDeltaMinor != 0.
	ReconcileAmountBreak NostroReconcileStatus = "AMOUNT_OR_DIRECTION_BREAK"
	// ReconcileUnmatchedBank indicates an entry on the correspondent camt.053 statement with no matching ledger Nostro item.
	ReconcileUnmatchedBank NostroReconcileStatus = "UNMATCHED_BANK_ENTRY"
	// ReconcileUnmatchedLedger indicates an in-transit ledger Nostro item that has not yet appeared on the correspondent camt.053.
	ReconcileUnmatchedLedger NostroReconcileStatus = "UNMATCHED_LEDGER_ITEM"
)

// NostroReconcileOptions configures automated Nostro statement reconciliation on FXTreasuryDesk.
type NostroReconcileOptions struct {
	From                    time.Time `json:"from,omitempty"`
	To                      time.Time `json:"to,omitempty"`
	PostSuspenseAdjustments bool      `json:"post_suspense_adjustments,omitempty"`
	SuspenseAccountID       string    `json:"suspense_account_id,omitempty"`
	FeeAccountID            string    `json:"fee_account_id,omitempty"`
	InterestAccountID       string    `json:"interest_account_id,omitempty"`
	AllowOpeningDiscrepancy bool      `json:"allow_opening_discrepancy,omitempty"`
	ReconciledAt            time.Time `json:"reconciled_at,omitempty"`
}

// NostroReconcileItem describes one classified Nostro reconciliation item or break.
type NostroReconcileItem struct {
	Status                 NostroReconcileStatus `json:"status"`
	MatchKey               string                `json:"match_key,omitempty"`
	UETR                   string                `json:"uetr,omitempty"`
	EndToEndID             string                `json:"end_to_end_id,omitempty"`
	StatementEntryRef      string                `json:"statement_entry_ref,omitempty"`
	LedgerTxID             string                `json:"ledger_tx_id,omitempty"`
	BankCreditDebitInd     string                `json:"bank_credit_debit_ind,omitempty"` // "CRDT" or "DBIT"
	LedgerEntryType        EntryType             `json:"ledger_entry_type,omitempty"`     // "DEBIT" or "CREDIT" on Nostro Asset
	BankSignedMinor        int64                 `json:"bank_signed_minor"`
	LedgerNostroDeltaMinor int64                 `json:"ledger_nostro_delta_minor"`
	BreakDeltaMinor        int64                 `json:"break_delta_minor"` // BankSignedMinor - LedgerNostroDeltaMinor
	AdjustmentTxID         string                `json:"adjustment_tx_id,omitempty"`
	Description            string                `json:"description,omitempty"`
}

// NostroReconcileReport summarizes Nostro camt.053 reconciliation outcomes, suspense postings, and balance proofs.
type NostroReconcileReport struct {
	DeskID                       string                `json:"desk_id"`
	StatementID                  string                `json:"statement_id"`
	Currency                     string                `json:"currency"`
	NostroAccountID              string                `json:"nostro_account_id"`
	StatementOpeningMinor        int64                 `json:"statement_opening_minor"`
	StatementClosingMinor        int64                 `json:"statement_closing_minor"`
	OpeningBookBalanceMinor      int64                 `json:"opening_book_balance_minor"`
	UnreconciledBookBalanceMinor int64                 `json:"unreconciled_book_balance_minor"`
	ReconciledBookBalanceMinor   int64                 `json:"reconciled_book_balance_minor"`
	UnmatchedInTransitMinor      int64                 `json:"unmatched_in_transit_minor"`
	SuspenseNetAdjustmentMinor   int64                 `json:"suspense_net_adjustment_minor"`
	Matched                      []NostroReconcileItem `json:"matched"`
	AmountBreaks                 []NostroReconcileItem `json:"amount_breaks"`
	UnmatchedBankEntries         []NostroReconcileItem `json:"unmatched_bank_entries"`
	UnmatchedLedgerItems         []NostroReconcileItem `json:"unmatched_ledger_items"`
	IgnoredPendingBankCount      int                   `json:"ignored_pending_bank_count"`
	AdjustmentTxIDs              []string              `json:"adjustment_tx_ids,omitempty"`
	TrialBalanceOK               bool                  `json:"trial_balance_ok"`
	ClosingReconciled            bool                  `json:"closing_reconciled"`
	IdempotentReplay             bool                  `json:"idempotent_replay"`
}

type nostroReconcileIdemEntry struct {
	fingerprint string
	posted      bool
	report      *NostroReconcileReport
}

func cloneNostroReconcileReport(r *NostroReconcileReport, replay bool) *NostroReconcileReport {
	cp := *r
	cp.Matched = append([]NostroReconcileItem(nil), r.Matched...)
	cp.AmountBreaks = append([]NostroReconcileItem(nil), r.AmountBreaks...)
	cp.UnmatchedBankEntries = append([]NostroReconcileItem(nil), r.UnmatchedBankEntries...)
	cp.UnmatchedLedgerItems = append([]NostroReconcileItem(nil), r.UnmatchedLedgerItems...)
	cp.AdjustmentTxIDs = append([]string(nil), r.AdjustmentTxIDs...)
	cp.IdempotentReplay = replay
	return &cp
}

func computeCamt053Fingerprint(stmt *Camt053Statement) string {
	h := sha256.New()
	h.Write([]byte(strings.TrimSpace(stmt.StatementID)))
	h.Write([]byte{0})
	h.Write([]byte(strings.ToUpper(strings.TrimSpace(stmt.Currency))))
	h.Write([]byte{0})
	h.Write([]byte(strconv.FormatInt(stmt.OpeningBalanceMinor, 10)))
	h.Write([]byte{'|'})
	h.Write([]byte(strconv.FormatInt(stmt.ClosingBalanceMinor, 10)))
	h.Write([]byte{0})
	for _, e := range stmt.Entries {
		h.Write([]byte(strings.TrimSpace(e.EntryRef)))
		h.Write([]byte{'|'})
		h.Write([]byte(strings.ToUpper(strings.TrimSpace(e.Status))))
		h.Write([]byte{'|'})
		h.Write([]byte(strings.ToUpper(strings.TrimSpace(e.CreditDebitInd))))
		h.Write([]byte{'|'})
		h.Write([]byte(strconv.FormatInt(e.AmountMinor, 10)))
		h.Write([]byte{'|'})
		h.Write([]byte(strconv.FormatInt(e.SignedAmountMinor, 10)))
		h.Write([]byte{'|'})
		h.Write([]byte(strings.TrimSpace(e.UETR)))
		h.Write([]byte{'|'})
		h.Write([]byte(strings.TrimSpace(e.EndToEndID)))
		h.Write([]byte{'|'})
		h.Write([]byte(strings.TrimSpace(e.TxID)))
		h.Write([]byte{';'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

type ledgerNostroCandidate struct {
	postingKey       string
	txID             string
	idempotencyKey   string
	externalRef      string
	uetr             string
	endToEndID       string
	entryType        EntryType
	signedDeltaMinor int64
	timestamp        time.Time
	description      string
	keys             []string
}

func looksLikeFeeDescription(desc string) bool {
	u := strings.ToUpper(desc)
	return strings.Contains(u, "FEE") ||
		strings.Contains(u, "CHARGE") ||
		strings.Contains(u, "CHG") ||
		strings.Contains(u, "BILLING") ||
		strings.Contains(u, "COMMISSION")
}

func looksLikeInterestDescription(desc string) bool {
	u := strings.ToUpper(desc)
	return strings.Contains(u, "INTEREST") ||
		strings.Contains(u, "OVERNIGHT INT") ||
		strings.Contains(u, "CREDIT INT") ||
		strings.Contains(u, "SWEEP INT")
}

func addUniqueNonEmptyKey(keys []string, raw string) []string {
	k := strings.TrimSpace(raw)
	if k == "" {
		return keys
	}
	for _, existing := range keys {
		if existing == k {
			return keys
		}
	}
	return append(keys, k)
}

// extractLedgerNostroCandidatesLocked extracts active (non-reversed, non-aborted-PvP) Nostro Reserve postings
// from sub in deterministic commit order along with all correlation keys (UETR, pacs.009 EndToEndID/TxID/InstrId,
// ExternalRef, IdempotencyKey, and TxID).
func (d *FXTreasuryDesk) extractLedgerNostroCandidatesLocked(ccy string, sub *Ledger, stmtID string, toCutoff time.Time) []ledgerNostroCandidate {
	nostroAccID := FXNostroReserveAccountID(ccy)

	sub.mu.RLock()
	txSnapshot := make([]Transaction, len(sub.committedTxs))
	for i, tx := range sub.committedTxs {
		txSnapshot[i] = cloneTransaction(tx)
	}
	txByID := make(map[string]struct{}, len(sub.txIndexByID))
	for k := range sub.txIndexByID {
		txByID[k] = struct{}{}
	}
	sub.mu.RUnlock()

	reconciledSet := d.reconciledNostroPostings[ccy]
	var candidates []ledgerNostroCandidate

	for _, tx := range txSnapshot {
		if !toCutoff.IsZero() && tx.Timestamp.After(toCutoff) {
			continue
		}
		// Skip reversed transactions and their contra-reversal entries (net 0)
		if tx.ReversedByTxID != "" || tx.ReversalOfTxID != "" {
			continue
		}
		// Skip internal PvP hold+abort pairs on SellCurrency that aborted before correspondent transmission (net 0)
		if strings.HasPrefix(tx.TxID, "pvp-hold-sell-") {
			uetrSuffix := strings.TrimPrefix(tx.TxID, "pvp-hold-sell-")
			if _, aborted := txByID["pvp-abort-sell-"+uetrSuffix]; aborted {
				continue
			}
		}
		if strings.HasPrefix(tx.TxID, "pvp-abort-sell-") {
			continue
		}
		// Skip reconciliation suspense adjustments posted by this or prior statement runs
		if tx.Metadata != nil && tx.Metadata["nostro_recon_adjustment"] == "true" {
			continue
		}

		for pIdx, p := range tx.Postings {
			if p.AccountID != nostroAccID {
				continue
			}
			pKey := tx.TxID + "#" + strconv.Itoa(pIdx)
			if reconciledSet != nil {
				if priorStmt, already := reconciledSet[pKey]; already && priorStmt != stmtID {
					continue
				}
			}

			var signedDelta int64
			if p.Type == EntryDebit {
				signedDelta = p.AmountCents
			} else {
				signedDelta = -p.AmountCents
			}

			var keys []string
			var candUETR, candE2E string

			if tx.Metadata != nil {
				if u := strings.TrimSpace(tx.Metadata["uetr"]); u != "" {
					candUETR = u
					keys = addUniqueNonEmptyKey(keys, u)
				}
				if e := strings.TrimSpace(tx.Metadata["end_to_end_id"]); e != "" {
					candE2E = e
					keys = addUniqueNonEmptyKey(keys, e)
				}
				keys = addUniqueNonEmptyKey(keys, tx.Metadata["tx_id"])
				keys = addUniqueNonEmptyKey(keys, tx.Metadata["entry_ref"])
			}

			if ext := strings.TrimSpace(tx.ExternalRef); ext != "" {
				if candUETR == "" && ValidateUETR(ext) == nil {
					candUETR = ext
				}
				keys = addUniqueNonEmptyKey(keys, ext)
			}

			// Enrich with PvP pacs.009 leg references if ExternalRef/candUETR maps to a settled PvP record
			lookupUETR := candUETR
			if lookupUETR == "" && strings.HasPrefix(tx.TxID, "pvp-hold-sell-") {
				lookupUETR = strings.TrimPrefix(tx.TxID, "pvp-hold-sell-")
			} else if lookupUETR == "" && strings.HasPrefix(tx.TxID, "pvp-settle-buy-") {
				lookupUETR = strings.TrimPrefix(tx.TxID, "pvp-settle-buy-")
			}
			if lookupUETR != "" {
				if pvp, ok := d.byUETR[lookupUETR]; ok && pvp.result != nil && pvp.result.Status == PvPStatusSettled {
					candUETR = pvp.uetr
					settleID := pvp.settlement
					keys = addUniqueNonEmptyKey(keys, pvp.uetr)
					keys = addUniqueNonEmptyKey(keys, settleID)
					if strings.HasPrefix(tx.TxID, "pvp-hold-sell-") {
						e2e := "E2E-SELL-" + settleID
						if candE2E == "" {
							candE2E = e2e
						}
						keys = addUniqueNonEmptyKey(keys, e2e)
						keys = addUniqueNonEmptyKey(keys, "TX-SELL-"+settleID)
						keys = addUniqueNonEmptyKey(keys, "INSTR-OUT-"+settleID)
					} else if strings.HasPrefix(tx.TxID, "pvp-settle-buy-") {
						e2e := "E2E-BUY-" + settleID
						if candE2E == "" {
							candE2E = e2e
						}
						keys = addUniqueNonEmptyKey(keys, e2e)
						keys = addUniqueNonEmptyKey(keys, "TX-BUY-"+settleID)
						keys = addUniqueNonEmptyKey(keys, "INSTR-IN-"+settleID)
					}
				}
			}

			keys = addUniqueNonEmptyKey(keys, tx.IdempotencyKey)
			keys = addUniqueNonEmptyKey(keys, tx.TxID)

			desc := tx.Description
			if strings.TrimSpace(p.Memo) != "" {
				desc = tx.Description + " [" + strings.TrimSpace(p.Memo) + "]"
			}

			candidates = append(candidates, ledgerNostroCandidate{
				postingKey:       pKey,
				txID:             tx.TxID,
				idempotencyKey:   tx.IdempotencyKey,
				externalRef:      tx.ExternalRef,
				uetr:             candUETR,
				endToEndID:       candE2E,
				entryType:        p.Type,
				signedDeltaMinor: signedDelta,
				timestamp:        tx.Timestamp,
				description:      desc,
				keys:             keys,
			})
		}
	}
	return candidates
}

// ReconcileNostroStatement reconciles BOOK entries in an ISO 20022 camt.053 statement against
// the currency's Nostro Reserve subledger on FXTreasuryDesk, classifying items into ReconcileMatched,
// ReconcileAmountBreak, ReconcileUnmatchedBank, and ReconcileUnmatchedLedger.
// When opts.PostSuspenseAdjustments == true, it atomically posts idempotent double-entry adjustment journals
// so TrialBalance remains 100% conserved and ReconciledBookBalanceMinor - UnmatchedInTransitMinor == stmt.ClosingBalanceMinor.
func (d *FXTreasuryDesk) ReconcileNostroStatement(stmt *Camt053Statement, opts NostroReconcileOptions) (*NostroReconcileReport, error) {
	if stmt == nil {
		return nil, fmt.Errorf("%w: nil Camt053Statement", ErrReconciliationFailed)
	}
	stmtID := strings.TrimSpace(stmt.StatementID)
	if stmtID == "" {
		return nil, fmt.Errorf("%w: statement_id is required", ErrReconciliationFailed)
	}
	ccy := strings.ToUpper(strings.TrimSpace(stmt.Currency))
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrReconciliationFailed, err)
	}

	// Verify internal statement conservation before touching the desk
	var checkBookedNet int64
	for i, e := range stmt.Entries {
		sts := strings.ToUpper(strings.TrimSpace(e.Status))
		if sts == "" {
			sts = "BOOK"
		}
		eCur := strings.ToUpper(strings.TrimSpace(e.Currency))
		if eCur != "" && eCur != ccy {
			return nil, fmt.Errorf("%w: entry[%d] currency %s != statement currency %s",
				ErrReconciliationFailed, i, eCur, ccy)
		}
		_, _, signed, err := normalizeEntryAmountAndDirection(
			e.AmountMinor,
			e.CreditDebitInd,
			e.SignedAmountMinor,
			fmt.Sprintf("stmt.Entries[%d]", i),
		)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrReconciliationFailed, err)
		}
		if sts == "BOOK" {
			next, ok := safeAddInt64(checkBookedNet, signed)
			if !ok {
				return nil, ErrArithmeticOverflow
			}
			checkBookedNet = next
		}
	}
	expectedClose, ok := safeAddInt64(stmt.OpeningBalanceMinor, checkBookedNet)
	if !ok {
		return nil, ErrArithmeticOverflow
	}
	if expectedClose != stmt.ClosingBalanceMinor {
		return nil, fmt.Errorf("%w: camt.053 OPBD(%d) + booked_entries(%d) == %d != CLBD(%d)",
			ErrReconciliationFailed, stmt.OpeningBalanceMinor, checkBookedNet, expectedClose, stmt.ClosingBalanceMinor)
	}

	fp := computeCamt053Fingerprint(stmt)

	d.mu.Lock()
	defer d.mu.Unlock()

	sub, ok := d.subLedgers[ccy]
	if !ok {
		return nil, fmt.Errorf("%w: currency %s is not configured on desk %s",
			ErrUnsupportedCurrency, ccy, d.cfg.DeskID)
	}

	idemKey := ccy + ":" + stmtID
	if existing, exists := d.reconciledStmts[idemKey]; exists {
		if existing.fingerprint != fp {
			return nil, fmt.Errorf("%w: statement %s (%s) reused with mutated entries or balances",
				ErrNostroReconcileConflict, stmtID, ccy)
		}
		// If already posted (or both dry-run), return idempotent replay directly
		if existing.posted || !opts.PostSuspenseAdjustments {
			return cloneNostroReconcileReport(existing.report, true), nil
		}
	}

	nostroAccID := FXNostroReserveAccountID(ccy)
	suspenseAccID := strings.TrimSpace(opts.SuspenseAccountID)
	if suspenseAccID == "" {
		suspenseAccID = FXNostroSuspenseAccountID(ccy)
	}
	feeAccID := strings.TrimSpace(opts.FeeAccountID)
	if feeAccID == "" {
		feeAccID = FXCorrespondentFeeAccountID(ccy)
	}
	interestAccID := strings.TrimSpace(opts.InterestAccountID)
	if interestAccID == "" {
		interestAccID = FXCorrespondentInterestAccountID(ccy)
	}

	reconciledAt := opts.ReconciledAt
	if reconciledAt.IsZero() {
		if !stmt.CreationDateTime.IsZero() {
			reconciledAt = stmt.CreationDateTime
		} else {
			reconciledAt = time.Now().UTC()
		}
	}

	unreconciledBookBal := sub.Balance(nostroAccID)
	openCandidates := d.extractLedgerNostroCandidatesLocked(ccy, sub, stmtID, opts.To)

	// Collect all reference strings present on BOOK entries in stmt so opening-balance detection never consumes a period match
	stmtRefs := make(map[string]struct{}, len(stmt.Entries)*4)
	for _, e := range stmt.Entries {
		sts := strings.ToUpper(strings.TrimSpace(e.Status))
		if sts != "" && sts != "BOOK" {
			continue
		}
		for _, r := range []string{e.UETR, e.EndToEndID, e.TxID, e.InstructionID, e.AcctSvcrRef, e.EntryRef} {
			if clean := strings.TrimSpace(r); clean != "" {
				stmtRefs[clean] = struct{}{}
			}
		}
	}
	isReferencedByStmt := func(cand ledgerNostroCandidate) bool {
		for _, k := range cand.keys {
			if _, ok := stmtRefs[k]; ok {
				return true
			}
		}
		return false
	}

	priorClosing := int64(0)
	if d.hasReconciledNostro[ccy] {
		priorClosing = d.reconciledNostroClosing[ccy]
	}

	var openingPostings []ledgerNostroCandidate
	var periodCandidates []ledgerNostroCandidate
	openingBookMinor := priorClosing

	if !opts.From.IsZero() {
		for _, c := range openCandidates {
			if c.timestamp.Before(opts.From) {
				openingPostings = append(openingPostings, c)
				openingBookMinor += c.signedDeltaMinor
			} else {
				periodCandidates = append(periodCandidates, c)
			}
		}
	} else if d.hasReconciledNostro[ccy] || stmt.OpeningBalanceMinor == 0 {
		periodCandidates = openCandidates
	} else {
		// First reconciliation on this currency with non-zero OPBD and no explicit From timestamp:
		// recognize leading unreferenced funding postings whose cumulative sum equals stmt.OpeningBalanceMinor.
		running := int64(0)
		matchedPrefix := -1
		for idx, c := range openCandidates {
			if isReferencedByStmt(c) {
				break
			}
			running += c.signedDeltaMinor
			if running == stmt.OpeningBalanceMinor {
				matchedPrefix = idx
				break
			}
		}
		if matchedPrefix >= 0 {
			openingPostings = openCandidates[:matchedPrefix+1]
			periodCandidates = openCandidates[matchedPrefix+1:]
			openingBookMinor = running
		} else {
			periodCandidates = openCandidates
		}
	}

	if openingBookMinor != stmt.OpeningBalanceMinor && !opts.AllowOpeningDiscrepancy {
		return nil, fmt.Errorf("%w: %s statement OPBD (%d) != ledger opening Nostro balance (%d)",
			ErrReconciliationFailed, ccy, stmt.OpeningBalanceMinor, openingBookMinor)
	}

	// Index periodCandidates by reference key in FIFO order
	keyToIndices := make(map[string][]int, len(periodCandidates)*4)
	for idx, c := range periodCandidates {
		for _, k := range c.keys {
			keyToIndices[k] = append(keyToIndices[k], idx)
		}
	}
	candUsed := make([]bool, len(periodCandidates))

	findCandidate := func(be Camt053Entry) (int, string, bool) {
		searchKeys := []string{
			strings.TrimSpace(be.UETR),
			strings.TrimSpace(be.EndToEndID),
			strings.TrimSpace(be.TxID),
			strings.TrimSpace(be.InstructionID),
			strings.TrimSpace(be.AcctSvcrRef),
			strings.TrimSpace(be.EntryRef),
		}
		for _, sk := range searchKeys {
			if sk == "" {
				continue
			}
			for _, cIdx := range keyToIndices[sk] {
				if !candUsed[cIdx] {
					return cIdx, sk, true
				}
			}
		}
		return -1, "", false
	}

	rep := &NostroReconcileReport{
		DeskID:                       d.cfg.DeskID,
		StatementID:                  stmtID,
		Currency:                     ccy,
		NostroAccountID:              nostroAccID,
		StatementOpeningMinor:        stmt.OpeningBalanceMinor,
		StatementClosingMinor:        stmt.ClosingBalanceMinor,
		OpeningBookBalanceMinor:      openingBookMinor,
		UnreconciledBookBalanceMinor: unreconciledBookBal,
	}

	var matchedCandIndices []int
	var breakCandIndices []int

	for _, be := range stmt.Entries {
		sts := strings.ToUpper(strings.TrimSpace(be.Status))
		if sts == "" {
			sts = "BOOK"
		}
		if sts != "BOOK" {
			rep.IgnoredPendingBankCount++
			continue
		}
		_, ind, bankSigned, _ := normalizeEntryAmountAndDirection(be.AmountMinor, be.CreditDebitInd, be.SignedAmountMinor, "entry")

		cIdx, matchedKey, found := findCandidate(be)
		if found {
			candUsed[cIdx] = true
			cand := periodCandidates[cIdx]
			diff := bankSigned - cand.signedDeltaMinor
			uetr := strings.TrimSpace(be.UETR)
			if uetr == "" {
				uetr = cand.uetr
			}
			e2e := strings.TrimSpace(be.EndToEndID)
			if e2e == "" {
				e2e = cand.endToEndID
			}
			desc := strings.TrimSpace(be.UnstructuredInfo)
			if desc == "" {
				desc = cand.description
			}

			if diff == 0 {
				matchedCandIndices = append(matchedCandIndices, cIdx)
				rep.Matched = append(rep.Matched, NostroReconcileItem{
					Status:                 ReconcileMatched,
					MatchKey:               matchedKey,
					UETR:                   uetr,
					EndToEndID:             e2e,
					StatementEntryRef:      strings.TrimSpace(be.EntryRef),
					LedgerTxID:             cand.txID,
					BankCreditDebitInd:     ind,
					LedgerEntryType:        cand.entryType,
					BankSignedMinor:        bankSigned,
					LedgerNostroDeltaMinor: cand.signedDeltaMinor,
					BreakDeltaMinor:        0,
					Description:            desc,
				})
			} else {
				breakCandIndices = append(breakCandIndices, cIdx)
				rep.AmountBreaks = append(rep.AmountBreaks, NostroReconcileItem{
					Status:                 ReconcileAmountBreak,
					MatchKey:               matchedKey,
					UETR:                   uetr,
					EndToEndID:             e2e,
					StatementEntryRef:      strings.TrimSpace(be.EntryRef),
					LedgerTxID:             cand.txID,
					BankCreditDebitInd:     ind,
					LedgerEntryType:        cand.entryType,
					BankSignedMinor:        bankSigned,
					LedgerNostroDeltaMinor: cand.signedDeltaMinor,
					BreakDeltaMinor:        diff,
					Description:            desc,
				})
			}
		} else {
			rep.UnmatchedBankEntries = append(rep.UnmatchedBankEntries, NostroReconcileItem{
				Status:                 ReconcileUnmatchedBank,
				UETR:                   strings.TrimSpace(be.UETR),
				EndToEndID:             strings.TrimSpace(be.EndToEndID),
				StatementEntryRef:      strings.TrimSpace(be.EntryRef),
				BankCreditDebitInd:     ind,
				BankSignedMinor:        bankSigned,
				LedgerNostroDeltaMinor: 0,
				BreakDeltaMinor:        bankSigned,
				Description:            strings.TrimSpace(be.UnstructuredInfo),
			})
		}
	}

	for cIdx, cand := range periodCandidates {
		if candUsed[cIdx] {
			continue
		}
		rep.UnmatchedLedgerItems = append(rep.UnmatchedLedgerItems, NostroReconcileItem{
			Status:                 ReconcileUnmatchedLedger,
			UETR:                   cand.uetr,
			EndToEndID:             cand.endToEndID,
			LedgerTxID:             cand.txID,
			LedgerEntryType:        cand.entryType,
			BankSignedMinor:        0,
			LedgerNostroDeltaMinor: cand.signedDeltaMinor,
			BreakDeltaMinor:        -cand.signedDeltaMinor,
			Description:            cand.description,
		})
		rep.UnmatchedInTransitMinor += cand.signedDeltaMinor
	}

	if opts.PostSuspenseAdjustments {
		postAdjustment := func(txID string, deltaMinor int64, offsetAccID string, kind string, extRef string, desc string) (string, error) {
			absAmt := deltaMinor
			if absAmt < 0 {
				absAmt = -absAmt
			}
			var postings []Posting
			if deltaMinor > 0 {
				// Bank balance higher than ledger -> Debit Nostro Asset (+), Credit Offset (+)
				postings = []Posting{
					{
						AccountID:   nostroAccID,
						Type:        EntryDebit,
						AmountCents: absAmt,
						AmountMinor: absAmt,
						Currency:    ccy,
						Memo:        desc,
					},
					{
						AccountID:   offsetAccID,
						Type:        EntryCredit,
						AmountCents: absAmt,
						AmountMinor: absAmt,
						Currency:    ccy,
						Memo:        desc,
					},
				}
			} else {
				// Bank balance lower than ledger -> Debit Offset, Credit Nostro Asset (-)
				postings = []Posting{
					{
						AccountID:   offsetAccID,
						Type:        EntryDebit,
						AmountCents: absAmt,
						AmountMinor: absAmt,
						Currency:    ccy,
						Memo:        desc,
					},
					{
						AccountID:   nostroAccID,
						Type:        EntryCredit,
						AmountCents: absAmt,
						AmountMinor: absAmt,
						Currency:    ccy,
						Memo:        desc,
					},
				}
			}
			committed, err := sub.CommitTransaction(Transaction{
				TxID:           txID,
				IdempotencyKey: txID,
				ExternalRef:    extRef,
				Description:    desc,
				Timestamp:      reconciledAt,
				Metadata: map[string]string{
					"nostro_recon_stmt_id":    stmtID,
					"nostro_recon_adjustment": "true",
					"nostro_recon_kind":       kind,
				},
				Postings: postings,
			})
			if err != nil {
				return "", err
			}
			return committed.TxID, nil
		}

		// If there is an explicitly permitted opening discrepancy, adjust opening first
		if opts.AllowOpeningDiscrepancy && openingBookMinor != stmt.OpeningBalanceMinor {
			openDiff := stmt.OpeningBalanceMinor - openingBookMinor
			adjID, err := postAdjustment(
				fmt.Sprintf("nostro-recon-open-%s-%s", strings.ToLower(ccy), stmtID),
				openDiff,
				suspenseAccID,
				"opening_adjustment",
				stmtID,
				fmt.Sprintf("Nostro opening balance suspense adjustment (%s)", stmtID),
			)
			if err != nil {
				return nil, err
			}
			rep.AdjustmentTxIDs = append(rep.AdjustmentTxIDs, adjID)
			rep.SuspenseNetAdjustmentMinor += openDiff
		}

		// 1. Post suspense adjustments for AmountOrDirectionBreaks
		for i := range rep.AmountBreaks {
			item := &rep.AmountBreaks[i]
			refSuffix := item.StatementEntryRef
			if refSuffix == "" {
				refSuffix = strconv.Itoa(i + 1)
			}
			txID := fmt.Sprintf("nostro-recon-brk-%s-%s-%d-%s", strings.ToLower(ccy), stmtID, i+1, refSuffix)
			extRef := item.UETR
			if extRef == "" {
				extRef = item.MatchKey
			}
			adjID, err := postAdjustment(
				txID,
				item.BreakDeltaMinor,
				suspenseAccID,
				"amount_break",
				extRef,
				fmt.Sprintf("Nostro reconciliation amount/direction break suspense (%s ref %s)", stmtID, item.MatchKey),
			)
			if err != nil {
				return nil, err
			}
			item.AdjustmentTxID = adjID
			rep.AdjustmentTxIDs = append(rep.AdjustmentTxIDs, adjID)
			rep.SuspenseNetAdjustmentMinor += item.BreakDeltaMinor
		}

		// 2. Post adjustments for UnmatchedBankEntries (fees -> FeeAccount, interest -> InterestAccount, else SuspenseAccount)
		for i := range rep.UnmatchedBankEntries {
			item := &rep.UnmatchedBankEntries[i]
			offsetAcc := suspenseAccID
			kind := "unmatched_bank_suspense"
			if item.BankSignedMinor < 0 && (opts.FeeAccountID != "" || looksLikeFeeDescription(item.Description)) {
				offsetAcc = feeAccID
				kind = "correspondent_fee"
			} else if item.BankSignedMinor > 0 && (opts.InterestAccountID != "" || looksLikeInterestDescription(item.Description)) {
				offsetAcc = interestAccID
				kind = "correspondent_interest"
			}
			refSuffix := item.StatementEntryRef
			if refSuffix == "" {
				refSuffix = strconv.Itoa(i + 1)
			}
			txID := fmt.Sprintf("nostro-recon-bnk-%s-%s-%d-%s", strings.ToLower(ccy), stmtID, i+1, refSuffix)
			extRef := item.UETR
			if extRef == "" {
				extRef = item.StatementEntryRef
			}
			desc := item.Description
			if desc == "" {
				desc = fmt.Sprintf("Correspondent camt.053 %s entry %s", item.BankCreditDebitInd, refSuffix)
			}
			adjID, err := postAdjustment(
				txID,
				item.BankSignedMinor,
				offsetAcc,
				kind,
				extRef,
				fmt.Sprintf("Nostro reconciliation bank entry (%s): %s", stmtID, desc),
			)
			if err != nil {
				return nil, err
			}
			item.AdjustmentTxID = adjID
			rep.AdjustmentTxIDs = append(rep.AdjustmentTxIDs, adjID)
			rep.SuspenseNetAdjustmentMinor += item.BankSignedMinor
		}

		// Mark opening, matched, and break-adjusted ledger postings as reconciled under stmtID
		if d.reconciledNostroPostings[ccy] == nil {
			d.reconciledNostroPostings[ccy] = make(map[string]string)
		}
		for _, op := range openingPostings {
			d.reconciledNostroPostings[ccy][op.postingKey] = stmtID
		}
		for _, idx := range matchedCandIndices {
			d.reconciledNostroPostings[ccy][periodCandidates[idx].postingKey] = stmtID
		}
		for _, idx := range breakCandIndices {
			d.reconciledNostroPostings[ccy][periodCandidates[idx].postingKey] = stmtID
		}
		d.reconciledNostroClosing[ccy] = stmt.ClosingBalanceMinor
		d.hasReconciledNostro[ccy] = true
	}

	rep.ReconciledBookBalanceMinor = sub.Balance(nostroAccID)
	tb, tbErr := sub.TrialBalance(ccy)
	rep.TrialBalanceOK = tbErr == nil && tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor
	rep.ClosingReconciled = (rep.ReconciledBookBalanceMinor - rep.UnmatchedInTransitMinor) == stmt.ClosingBalanceMinor

	d.reconciledStmts[idemKey] = &nostroReconcileIdemEntry{
		fingerprint: fp,
		posted:      opts.PostSuspenseAdjustments,
		report:      cloneNostroReconcileReport(rep, false),
	}
	return rep, nil
}

// Camt054EntryOutcome reports how one intraday camt.054 <Ntry> was processed on FXTreasuryDesk.
type Camt054EntryOutcome struct {
	EntryKey          string `json:"entry_key"`
	EntryRef          string `json:"entry_ref"`
	UETR              string `json:"uetr,omitempty"`
	Status            string `json:"status"` // "BOOK" or "PDNG"
	CreditDebitInd    string `json:"credit_debit_ind"`
	SignedAmountMinor int64  `json:"signed_amount_minor"`
	Action            string `json:"action"` // "BOOKED", "CONFIRMED", "PENDING", "AMOUNT_BREAK"
	LedgerTxID        string `json:"ledger_tx_id,omitempty"`
	IdempotentReplay  bool   `json:"idempotent_replay"`
}

// Camt054IngestResult summarizes intraday camt.054 ingestion, idempotency, and live Nostro balance tracking.
type Camt054IngestResult struct {
	DeskID                    string                `json:"desk_id"`
	NotificationID            string                `json:"notification_id"`
	Currency                  string                `json:"currency"`
	BookedCount               int                   `json:"booked_count"`
	ConfirmedCount            int                   `json:"confirmed_count"`
	PendingCount              int                   `json:"pending_count"`
	AmountBreakCount          int                   `json:"amount_break_count"`
	PostedTxIDs               []string              `json:"posted_tx_ids,omitempty"`
	NostroReserveBalanceMinor int64                 `json:"nostro_reserve_balance_minor"`
	IntradayConfirmedNetMinor int64                 `json:"intraday_confirmed_net_minor"`
	IntradayPendingNetMinor   int64                 `json:"intraday_pending_net_minor"`
	ProjectedAvailableMinor   int64                 `json:"projected_available_minor"`
	TrialBalanceOK            bool                  `json:"trial_balance_ok"`
	Entries                   []Camt054EntryOutcome `json:"entries"`
	IdempotentReplay          bool                  `json:"idempotent_replay"`
}

type camt054NotifIdemEntry struct {
	fingerprint string
	result      *Camt054IngestResult
}

type camt054StoredEntry struct {
	currency          string
	notificationID    string
	entryKey          string
	entryRef          string
	uetr              string
	endToEndID        string
	creditDebitInd    string
	amountMinor       int64
	signedAmountMinor int64
	status            string // "BOOK" or "PDNG"
	action            string
	ledgerTxID        string
	valueTime         time.Time
	description       string
}

func cloneCamt054IngestResult(r *Camt054IngestResult, replay bool) *Camt054IngestResult {
	cp := *r
	cp.PostedTxIDs = append([]string(nil), r.PostedTxIDs...)
	cp.Entries = make([]Camt054EntryOutcome, len(r.Entries))
	copy(cp.Entries, r.Entries)
	if replay {
		for i := range cp.Entries {
			cp.Entries[i].IdempotentReplay = true
		}
	}
	cp.IdempotentReplay = replay
	return &cp
}

func computeCamt054Fingerprint(ntf *Camt054Notification) string {
	h := sha256.New()
	h.Write([]byte(strings.TrimSpace(ntf.NotificationID)))
	h.Write([]byte{0})
	h.Write([]byte(strings.ToUpper(strings.TrimSpace(ntf.Currency))))
	h.Write([]byte{0})
	for _, e := range ntf.Entries {
		h.Write([]byte(strings.TrimSpace(e.EntryRef)))
		h.Write([]byte{'|'})
		h.Write([]byte(strings.TrimSpace(e.UETR)))
		h.Write([]byte{'|'})
		h.Write([]byte(strings.ToUpper(strings.TrimSpace(e.Status))))
		h.Write([]byte{'|'})
		h.Write([]byte(strings.ToUpper(strings.TrimSpace(e.CreditDebitInd))))
		h.Write([]byte{'|'})
		h.Write([]byte(strconv.FormatInt(e.AmountMinor, 10)))
		h.Write([]byte{';'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (d *FXTreasuryDesk) computeIntradayCamt054TotalsLocked(ccy string) (confirmedNet int64, pendingNet int64) {
	for _, st := range d.camt054Entries {
		if st.currency != ccy {
			continue
		}
		if st.status == "BOOK" {
			confirmedNet += st.signedAmountMinor
		} else if st.status == "PDNG" {
			pendingNet += st.signedAmountMinor
		}
	}
	return confirmedNet, pendingNet
}

// IngestIntradayCamt054 records and confirms real-time ISO 20022 camt.054.001.08 debit/credit notifications
// idempotently by (NotificationID, EntryRef/UETR). Matching existing ledger Nostro postings are confirmed
// without double-posting; new BOOK entries post balanced Nostro journals; PDNG entries update pending liquidity.
func (d *FXTreasuryDesk) IngestIntradayCamt054(ntf *Camt054Notification) (*Camt054IngestResult, error) {
	if ntf == nil {
		return nil, fmt.Errorf("%w: nil Camt054Notification", ErrInvalidISO20022)
	}
	ntfID := strings.TrimSpace(ntf.NotificationID)
	if ntfID == "" {
		return nil, fmt.Errorf("%w: notification_id is required", ErrInvalidISO20022)
	}
	if len(ntf.Entries) == 0 {
		return nil, fmt.Errorf("%w: camt.054 notification contains zero entries", ErrInvalidISO20022)
	}
	ccy := strings.ToUpper(strings.TrimSpace(ntf.Currency))
	if ccy == "" {
		ccy = strings.ToUpper(strings.TrimSpace(ntf.Entries[0].Currency))
	}
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidISO20022, err)
	}
	if strings.TrimSpace(ntf.AccountIBAN) != "" || strings.TrimSpace(ntf.AccountOtherID) != "" {
		if _, _, err := validateAccountChoice(ntf.AccountIBAN, ntf.AccountOtherID, "Ntfctn.Acct"); err != nil {
			return nil, err
		}
	}
	if svcr := strings.TrimSpace(ntf.ServicerBIC); svcr != "" {
		if err := ValidateBICFI(svcr); err != nil {
			return nil, fmt.Errorf("%w: ServicerBIC: %w", ErrInvalidISO20022, err)
		}
	}

	// Pre-validate all entries before mutating desk state
	type validatedEntry struct {
		entry    Camt054Entry
		absMinor int64
		ind      string
		signed   int64
		status   string
		entryKey string
	}
	validated := make([]validatedEntry, 0, len(ntf.Entries))
	seenBatchKeys := make(map[string]struct{}, len(ntf.Entries))
	for i, e := range ntf.Entries {
		ref := strings.TrimSpace(e.EntryRef)
		uetr := strings.TrimSpace(e.UETR)
		if ref == "" && uetr == "" {
			return nil, fmt.Errorf("%w: entry[%d] requires EntryRef or UETR", ErrInvalidISO20022, i)
		}
		if uetr != "" {
			if err := ValidateUETR(uetr); err != nil {
				return nil, fmt.Errorf("%w: entry[%d].UETR: %w", ErrInvalidISO20022, i, err)
			}
		}
		eCur := strings.ToUpper(strings.TrimSpace(e.Currency))
		if eCur == "" {
			eCur = ccy
		}
		if eCur != ccy {
			return nil, fmt.Errorf("%w: entry[%d] currency %s != notification currency %s",
				ErrInvalidISO20022, i, eCur, ccy)
		}
		absMinor, ind, signed, err := normalizeEntryAmountAndDirection(
			e.AmountMinor,
			e.CreditDebitInd,
			e.SignedAmountMinor,
			fmt.Sprintf("ntf.Entries[%d]", i),
		)
		if err != nil {
			return nil, err
		}
		sts := strings.ToUpper(strings.TrimSpace(e.Status))
		if sts == "" {
			sts = "BOOK"
		}
		if sts != "BOOK" && sts != "PDNG" {
			return nil, fmt.Errorf("%w: entry[%d] status %q must be BOOK or PDNG", ErrInvalidISO20022, i, sts)
		}
		key := uetr
		if key == "" {
			key = ref
		}
		if _, dup := seenBatchKeys[key]; dup {
			return nil, fmt.Errorf("%w: duplicate entry key %q within notification %q",
				ErrInvalidISO20022, key, ntfID)
		}
		seenBatchKeys[key] = struct{}{}
		validated = append(validated, validatedEntry{
			entry:    e,
			absMinor: absMinor,
			ind:      ind,
			signed:   signed,
			status:   sts,
			entryKey: key,
		})
	}

	fp := computeCamt054Fingerprint(ntf)

	d.mu.Lock()
	defer d.mu.Unlock()

	sub, ok := d.subLedgers[ccy]
	if !ok {
		return nil, fmt.Errorf("%w: currency %s is not configured on desk %s",
			ErrUnsupportedCurrency, ccy, d.cfg.DeskID)
	}

	notifMapKey := ccy + ":" + ntfID
	if prevNotif, exists := d.camt054ByNotif[notifMapKey]; exists {
		if prevNotif.fingerprint != fp {
			return nil, fmt.Errorf("%w: notification_id %q reused with conflicting payload", ErrCamt054Conflict, ntfID)
		}
		// Refresh live Nostro balance in replay snapshot while marking IdempotentReplay: true
		replay := cloneCamt054IngestResult(prevNotif.result, true)
		replay.NostroReserveBalanceMinor = sub.Balance(FXNostroReserveAccountID(ccy))
		confNet, pendNet := d.computeIntradayCamt054TotalsLocked(ccy)
		replay.IntradayConfirmedNetMinor = confNet
		replay.IntradayPendingNetMinor = pendNet
		replay.ProjectedAvailableMinor = replay.NostroReserveBalanceMinor + pendNet
		return replay, nil
	}

	// Check entry-level conflicts before posting any journal entries
	for _, ve := range validated {
		globalEntryKey := ccy + ":" + ve.entryKey
		if prev, exists := d.camt054Entries[globalEntryKey]; exists {
			if prev.amountMinor != ve.absMinor || prev.creditDebitInd != ve.ind {
				return nil, fmt.Errorf("%w: entry %q reused with conflicting amount/direction",
					ErrCamt054Conflict, ve.entryKey)
			}
			// Disallow regressing an already BOOKED entry back to PDNG
			if prev.status == "BOOK" && ve.status == "PDNG" {
				return nil, fmt.Errorf("%w: entry %q cannot regress from BOOK to PDNG",
					ErrCamt054Conflict, ve.entryKey)
			}
		}
	}

	candidates := d.extractLedgerNostroCandidatesLocked(ccy, sub, "", time.Time{})
	candUsed := make([]bool, len(candidates))

	findMatchingLedger := func(e Camt054Entry) (int, bool) {
		search := []string{
			strings.TrimSpace(e.UETR),
			strings.TrimSpace(e.EndToEndID),
			strings.TrimSpace(e.TxID),
			strings.TrimSpace(e.InstructionID),
			strings.TrimSpace(e.AcctSvcrRef),
			strings.TrimSpace(e.EntryRef),
		}
		for _, sk := range search {
			if sk == "" {
				continue
			}
			for idx, cand := range candidates {
				if candUsed[idx] {
					continue
				}
				for _, ck := range cand.keys {
					if ck == sk {
						return idx, true
					}
				}
			}
		}
		return -1, false
	}

	nostroAccID := FXNostroReserveAccountID(ccy)
	clearingAccID := FXCounterpartyClearingAccountID(ccy)
	suspenseAccID := FXNostroSuspenseAccountID(ccy)
	feeAccID := FXCorrespondentFeeAccountID(ccy)
	interestAccID := FXCorrespondentInterestAccountID(ccy)

	res := &Camt054IngestResult{
		DeskID:         d.cfg.DeskID,
		NotificationID: ntfID,
		Currency:       ccy,
		Entries:        make([]Camt054EntryOutcome, 0, len(validated)),
	}

	allReplayed := true
	for _, ve := range validated {
		globalEntryKey := ccy + ":" + ve.entryKey
		if prev, exists := d.camt054Entries[globalEntryKey]; exists && prev.status == ve.status {
			res.Entries = append(res.Entries, Camt054EntryOutcome{
				EntryKey:          ve.entryKey,
				EntryRef:          strings.TrimSpace(ve.entry.EntryRef),
				UETR:              strings.TrimSpace(ve.entry.UETR),
				Status:            ve.status,
				CreditDebitInd:    ve.ind,
				SignedAmountMinor: ve.signed,
				Action:            prev.action,
				LedgerTxID:        prev.ledgerTxID,
				IdempotentReplay:  true,
			})
			switch prev.action {
			case "BOOKED":
				res.BookedCount++
			case "CONFIRMED":
				res.ConfirmedCount++
			case "PENDING":
				res.PendingCount++
			case "AMOUNT_BREAK":
				res.AmountBreakCount++
			}
			continue
		}
		allReplayed = false

		valTime := ve.entry.ValueDate
		if valTime.IsZero() {
			valTime = ve.entry.BookingDate
		}
		if valTime.IsZero() {
			if !ntf.CreationDateTime.IsZero() {
				valTime = ntf.CreationDateTime
			} else {
				valTime = time.Now().UTC()
			}
		}

		if ve.status == "PDNG" {
			d.camt054Entries[globalEntryKey] = &camt054StoredEntry{
				currency:          ccy,
				notificationID:    ntfID,
				entryKey:          ve.entryKey,
				entryRef:          strings.TrimSpace(ve.entry.EntryRef),
				uetr:              strings.TrimSpace(ve.entry.UETR),
				endToEndID:        strings.TrimSpace(ve.entry.EndToEndID),
				creditDebitInd:    ve.ind,
				amountMinor:       ve.absMinor,
				signedAmountMinor: ve.signed,
				status:            "PDNG",
				action:            "PENDING",
				valueTime:         valTime,
				description:       strings.TrimSpace(ve.entry.RemittanceUstrd),
			}
			res.PendingCount++
			res.Entries = append(res.Entries, Camt054EntryOutcome{
				EntryKey:          ve.entryKey,
				EntryRef:          strings.TrimSpace(ve.entry.EntryRef),
				UETR:              strings.TrimSpace(ve.entry.UETR),
				Status:            "PDNG",
				CreditDebitInd:    ve.ind,
				SignedAmountMinor: ve.signed,
				Action:            "PENDING",
			})
			continue
		}

		// Status == "BOOK": check if already posted on our Nostro subledger (e.g., settled PvP leg or prior funding)
		if cIdx, found := findMatchingLedger(ve.entry); found {
			candUsed[cIdx] = true
			cand := candidates[cIdx]
			action := "CONFIRMED"
			if cand.signedDeltaMinor != ve.signed {
				action = "AMOUNT_BREAK"
				res.AmountBreakCount++
			} else {
				res.ConfirmedCount++
			}
			d.camt054Entries[globalEntryKey] = &camt054StoredEntry{
				currency:          ccy,
				notificationID:    ntfID,
				entryKey:          ve.entryKey,
				entryRef:          strings.TrimSpace(ve.entry.EntryRef),
				uetr:              strings.TrimSpace(ve.entry.UETR),
				endToEndID:        strings.TrimSpace(ve.entry.EndToEndID),
				creditDebitInd:    ve.ind,
				amountMinor:       ve.absMinor,
				signedAmountMinor: ve.signed,
				status:            "BOOK",
				action:            action,
				ledgerTxID:        cand.txID,
				valueTime:         valTime,
				description:       strings.TrimSpace(ve.entry.RemittanceUstrd),
			}
			res.Entries = append(res.Entries, Camt054EntryOutcome{
				EntryKey:          ve.entryKey,
				EntryRef:          strings.TrimSpace(ve.entry.EntryRef),
				UETR:              strings.TrimSpace(ve.entry.UETR),
				Status:            "BOOK",
				CreditDebitInd:    ve.ind,
				SignedAmountMinor: ve.signed,
				Action:            action,
				LedgerTxID:        cand.txID,
			})
			continue
		}

		// New intraday BOOK correspondent credit/debit -> post balanced double-entry Nostro journal
		txID := fmt.Sprintf("camt054-book-%s-%s", strings.ToLower(ccy), ve.entryKey)
		desc := strings.TrimSpace(ve.entry.RemittanceUstrd)
		if desc == "" {
			desc = fmt.Sprintf("Intraday camt.054 %s (%s)", ve.ind, ntfID)
		}

		var postings []Posting
		if ve.signed > 0 {
			offsetAcc := clearingAccID
			if looksLikeInterestDescription(desc) {
				offsetAcc = interestAccID
			}
			postings = []Posting{
				{
					AccountID:   nostroAccID,
					Type:        EntryDebit,
					AmountCents: ve.absMinor,
					AmountMinor: ve.absMinor,
					Currency:    ccy,
					Memo:        desc,
				},
				{
					AccountID:   offsetAcc,
					Type:        EntryCredit,
					AmountCents: ve.absMinor,
					AmountMinor: ve.absMinor,
					Currency:    ccy,
					Memo:        desc,
				},
			}
		} else {
			offsetAcc := suspenseAccID
			if looksLikeFeeDescription(desc) {
				offsetAcc = feeAccID
			}
			postings = []Posting{
				{
					AccountID:   offsetAcc,
					Type:        EntryDebit,
					AmountCents: ve.absMinor,
					AmountMinor: ve.absMinor,
					Currency:    ccy,
					Memo:        desc,
				},
				{
					AccountID:   nostroAccID,
					Type:        EntryCredit,
					AmountCents: ve.absMinor,
					AmountMinor: ve.absMinor,
					Currency:    ccy,
					Memo:        desc,
				},
			}
		}

		meta := map[string]string{
			"camt054_notification_id": ntfID,
			"entry_ref":               strings.TrimSpace(ve.entry.EntryRef),
		}
		if u := strings.TrimSpace(ve.entry.UETR); u != "" {
			meta["uetr"] = u
		}
		if e2e := strings.TrimSpace(ve.entry.EndToEndID); e2e != "" {
			meta["end_to_end_id"] = e2e
		}
		if tid := strings.TrimSpace(ve.entry.TxID); tid != "" {
			meta["tx_id"] = tid
		}

		committed, err := sub.CommitTransaction(Transaction{
			TxID:           txID,
			IdempotencyKey: txID,
			ExternalRef:    ve.entryKey,
			Description:    desc,
			Timestamp:      valTime,
			Metadata:       meta,
			Postings:       postings,
		})
		if err != nil {
			return nil, err
		}

		d.camt054Entries[globalEntryKey] = &camt054StoredEntry{
			currency:          ccy,
			notificationID:    ntfID,
			entryKey:          ve.entryKey,
			entryRef:          strings.TrimSpace(ve.entry.EntryRef),
			uetr:              strings.TrimSpace(ve.entry.UETR),
			endToEndID:        strings.TrimSpace(ve.entry.EndToEndID),
			creditDebitInd:    ve.ind,
			amountMinor:       ve.absMinor,
			signedAmountMinor: ve.signed,
			status:            "BOOK",
			action:            "BOOKED",
			ledgerTxID:        committed.TxID,
			valueTime:         valTime,
			description:       desc,
		}
		res.BookedCount++
		res.PostedTxIDs = append(res.PostedTxIDs, committed.TxID)
		res.Entries = append(res.Entries, Camt054EntryOutcome{
			EntryKey:          ve.entryKey,
			EntryRef:          strings.TrimSpace(ve.entry.EntryRef),
			UETR:              strings.TrimSpace(ve.entry.UETR),
			Status:            "BOOK",
			CreditDebitInd:    ve.ind,
			SignedAmountMinor: ve.signed,
			Action:            "BOOKED",
			LedgerTxID:        committed.TxID,
		})
	}

	res.NostroReserveBalanceMinor = sub.Balance(nostroAccID)
	confNet, pendNet := d.computeIntradayCamt054TotalsLocked(ccy)
	res.IntradayConfirmedNetMinor = confNet
	res.IntradayPendingNetMinor = pendNet
	res.ProjectedAvailableMinor = res.NostroReserveBalanceMinor + pendNet
	tb, tbErr := sub.TrialBalance(ccy)
	res.TrialBalanceOK = tbErr == nil && tb.Balanced && tb.TotalDebitMinor == tb.TotalCreditMinor
	res.IdempotentReplay = allReplayed

	d.camt054ByNotif[notifMapKey] = &camt054NotifIdemEntry{
		fingerprint: fp,
		result:      cloneCamt054IngestResult(res, false),
	}
	return res, nil
}

// ============================================================================
// 3. Basel III BCBS 248 Intraday Liquidity Stress Simulator
// ============================================================================

// ApplyHaircut computes round_half_even(amountMinor * (10000 - haircutBps) / 10000) using exact math/big.Int arithmetic.
func ApplyHaircut(amountMinor int64, haircutBps int64) int64 {
	if amountMinor == 0 || haircutBps <= 0 {
		return amountMinor
	}
	if haircutBps >= 10_000 {
		return 0
	}
	num := new(big.Int).Mul(big.NewInt(amountMinor), big.NewInt(10_000-haircutBps))
	return RoundBigQuoRem(num, big.NewInt(10_000), RoundHalfEven).Int64()
}

func scaleMinorByBpsBankers(amountMinor int64, stressBps int64) (int64, error) {
	if stressBps == 0 || amountMinor == 0 {
		return amountMinor, nil
	}
	num := new(big.Int).Mul(big.NewInt(amountMinor), big.NewInt(10_000+stressBps))
	res := RoundBigQuoRem(num, big.NewInt(10_000), RoundHalfEven)
	if !res.IsInt64() {
		return 0, ErrArithmeticOverflow
	}
	return res.Int64(), nil
}

// IntradayCashflowEvent represents one scheduled or projected intraday liquidity inflow ("CRDT") or outflow ("DBIT").
type IntradayCashflowEvent struct {
	EventID                    string    `json:"event_id"`
	Timestamp                  time.Time `json:"timestamp"`
	Currency                   string    `json:"currency"`
	AmountMinor                int64     `json:"amount_minor"`
	Direction                  string    `json:"direction"` // "CRDT" (inflow) or "DBIT" (outflow)
	CounterpartyID             string    `json:"counterparty_id,omitempty"`
	IsCentralBank              bool      `json:"is_central_bank,omitempty"`
	ExemptFromOutflowStress    bool      `json:"exempt_from_outflow_stress,omitempty"`
	TimeSpecificObligationFlag bool      `json:"time_specific_obligation_flag,omitempty"`
	PvPProtected               bool      `json:"pvp_protected,omitempty"`
	UETR                       string    `json:"uetr,omitempty"`
	Description                string    `json:"description,omitempty"`
}

// IntradayStressScenario defines BCBS 248 intraday liquidity stress parameters.
type IntradayStressScenario struct {
	ScenarioID             string   `json:"scenario_id,omitempty"`
	CreditLineHaircutBps   int64    `json:"credit_line_haircut_bps,omitempty"` // [0, 10000]
	InboundDelayMinutes    int      `json:"inbound_delay_minutes,omitempty"`   // >= 0; delays non-central-bank CRDT inflows
	CounterpartyDefaultIDs []string `json:"counterparty_default_ids,omitempty"`
	OutflowStressBps       int64    `json:"outflow_stress_bps,omitempty"` // >= 0; scales correspondent/discretionary DBIT outflows
}

// IntradayLiquidityRequest configures a standalone or Nostro-seeded BCBS 248 intraday liquidity simulation.
type IntradayLiquidityRequest struct {
	Currency                  string                  `json:"currency"`
	WindowStart               time.Time               `json:"window_start"`
	WindowEnd                 time.Time               `json:"window_end"`
	BucketMinutes             int                     `json:"bucket_minutes,omitempty"` // defaults to 1 minute
	OpeningNostroReserveMinor int64                   `json:"opening_nostro_reserve_minor"`
	CommittedCreditLineMinor  int64                   `json:"committed_credit_line_minor,omitempty"`
	ReserveFloorMinor         int64                   `json:"reserve_floor_minor,omitempty"`
	Events                    []IntradayCashflowEvent `json:"events"`
	Scenario                  IntradayStressScenario  `json:"scenario"`
}

// IntradayLiquidityBucket captures chronological intraday cashflows, cumulative net position, and buffer at one bucket timestamp.
type IntradayLiquidityBucket struct {
	Timestamp                  time.Time `json:"timestamp"`
	GrossInflowsMinor          int64     `json:"gross_inflows_minor"`
	GrossOutflowsMinor         int64     `json:"gross_outflows_minor"`
	NetFlowMinor               int64     `json:"net_flow_minor"`
	CumulativeNetPositionMinor int64     `json:"cumulative_net_position_minor"`
	AvailableBufferMinor       int64     `json:"available_buffer_minor"`
	TimeSpecificOutflowsMinor  int64     `json:"time_specific_outflows_minor,omitempty"`
	TimeSpecificObligations    int       `json:"time_specific_obligations,omitempty"`
}

// IntradayLiquidityReport reports Basel III BCBS 248 intraday liquidity usage, peak buffer drawdown,
// time-specific obligation performance, Herstatt vs PvP counterparty default impact, and survival horizon.
type IntradayLiquidityReport struct {
	ScenarioID                    string                    `json:"scenario_id,omitempty"`
	Currency                      string                    `json:"currency"`
	WindowStart                   time.Time                 `json:"window_start"`
	WindowEnd                     time.Time                 `json:"window_end"`
	BucketMinutes                 int                       `json:"bucket_minutes"`
	OpeningNostroReserveMinor     int64                     `json:"opening_nostro_reserve_minor"`
	AvailableCreditLineMinor      int64                     `json:"available_credit_line_minor"`
	OpeningAvailableLiquidityMinor int64                    `json:"opening_available_liquidity_minor"`
	ClosingLiquidityBufferMinor   int64                     `json:"closing_liquidity_buffer_minor"`
	ReserveFloorMinor             int64                     `json:"reserve_floor_minor"`
	DailyMaxLiquidityUsageMinor   int64                     `json:"daily_max_liquidity_usage_minor"`
	MinLiquidityBufferMinor       int64                     `json:"min_liquidity_buffer_minor"`
	PeakUsageTime                 time.Time                 `json:"peak_usage_time"`
	TotalGrossOutflowsMinor       int64                     `json:"total_gross_outflows_minor"`
	TotalGrossInflowsMinor        int64                     `json:"total_gross_inflows_minor"`
	DelayedInflowsDroppedEODMinor int64                     `json:"delayed_inflows_dropped_eod_minor"`
	DefaultedInflowsDroppedMinor  int64                     `json:"defaulted_inflows_dropped_minor"`
	HerstattExposureMinor         int64                     `json:"herstatt_exposure_minor"`
	PvPProtectedOutflowsSavedMinor int64                    `json:"pvp_protected_outflows_saved_minor"`
	TimeSpecificTotalMinor        int64                     `json:"time_specific_total_minor"`
	TimeSpecificMissedCount       int                       `json:"time_specific_missed_count"`
	LiquidityCoverageBps          int64                     `json:"liquidity_coverage_bps"`
	ReserveFloorBreached          bool                      `json:"reserve_floor_breached"`
	FirstBreachTime               *time.Time                `json:"first_breach_time,omitempty"`
	SurvivalHorizonMinutes        int                       `json:"survival_horizon_minutes"`
	Buckets                       []IntradayLiquidityBucket `json:"buckets"`
}

// SimulateIntradayLiquidity executes a deterministic Basel III BCBS 248 intraday liquidity stress simulation
// using exact int64 and math/big integer arithmetic across chronological minute buckets.
func SimulateIntradayLiquidity(req IntradayLiquidityRequest) (*IntradayLiquidityReport, error) {
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidLiquiditySimulation, err)
	}
	if req.WindowStart.IsZero() || req.WindowEnd.IsZero() || !req.WindowEnd.After(req.WindowStart) {
		return nil, fmt.Errorf("%w: window_end must be strictly after non-zero window_start",
			ErrInvalidLiquiditySimulation)
	}
	if req.CommittedCreditLineMinor < 0 {
		return nil, fmt.Errorf("%w: committed_credit_line_minor (%d) cannot be negative",
			ErrInvalidLiquiditySimulation, req.CommittedCreditLineMinor)
	}
	if req.Scenario.CreditLineHaircutBps < 0 || req.Scenario.CreditLineHaircutBps > 10_000 {
		return nil, fmt.Errorf("%w: credit_line_haircut_bps (%d) outside [0, 10000]",
			ErrInvalidLiquiditySimulation, req.Scenario.CreditLineHaircutBps)
	}
	if req.Scenario.InboundDelayMinutes < 0 {
		return nil, fmt.Errorf("%w: inbound_delay_minutes (%d) cannot be negative",
			ErrInvalidLiquiditySimulation, req.Scenario.InboundDelayMinutes)
	}
	if req.Scenario.OutflowStressBps < 0 {
		return nil, fmt.Errorf("%w: outflow_stress_bps (%d) cannot be negative",
			ErrInvalidLiquiditySimulation, req.Scenario.OutflowStressBps)
	}

	bucketMins := req.BucketMinutes
	if bucketMins <= 0 {
		bucketMins = 1
	}
	bucketDur := time.Duration(bucketMins) * time.Minute
	winStart := req.WindowStart.UTC()
	winEnd := req.WindowEnd.UTC()
	fullWindowMinutes := int(winEnd.Sub(winStart) / time.Minute)

	availCreditMinor := ApplyHaircut(req.CommittedCreditLineMinor, req.Scenario.CreditLineHaircutBps)
	openingAvailMinor, ok := safeAddInt64(req.OpeningNostroReserveMinor, availCreditMinor)
	if !ok {
		return nil, ErrArithmeticOverflow
	}

	defaultedSet := make(map[string]struct{}, len(req.Scenario.CounterpartyDefaultIDs))
	for _, rawID := range req.Scenario.CounterpartyDefaultIDs {
		if id := strings.ToUpper(strings.TrimSpace(rawID)); id != "" {
			defaultedSet[id] = struct{}{}
		}
	}

	type bucketAccum struct {
		ts               time.Time
		inflows          int64
		outflows         int64
		timeSpecOutflows int64
		timeSpecCount    int
	}
	bucketMap := make(map[int64]*bucketAccum, len(req.Events)+2)
	getBucket := func(ts time.Time) *bucketAccum {
		u := ts.UTC()
		if bucketMins > 1 {
			elapsed := u.Sub(winStart)
			steps := elapsed / bucketDur
			u = winStart.Add(steps * bucketDur)
		} else {
			// Truncate to minute offset from winStart (preserving exact minute timestamps)
			elapsed := u.Sub(winStart)
			steps := elapsed / time.Minute
			u = winStart.Add(steps * time.Minute)
		}
		key := u.Unix()
		b, exists := bucketMap[key]
		if !exists {
			b = &bucketAccum{ts: u}
			bucketMap[key] = b
		}
		return b
	}

	var totalGrossOutflows int64
	var totalGrossInflows int64
	var delayedDroppedEOD int64
	var defaultedInflowsDropped int64
	var herstattExposure int64
	var pvpOutflowsSaved int64
	var timeSpecTotal int64

	delayDur := time.Duration(req.Scenario.InboundDelayMinutes) * time.Minute

	for i, ev := range req.Events {
		eCur := strings.ToUpper(strings.TrimSpace(ev.Currency))
		if eCur == "" {
			eCur = ccy
		}
		if eCur != ccy {
			return nil, fmt.Errorf("%w: event[%d] currency %s != simulation currency %s",
				ErrInvalidLiquiditySimulation, i, eCur, ccy)
		}
		if ev.AmountMinor <= 0 {
			return nil, fmt.Errorf("%w: event[%d] amount_minor (%d) must be > 0",
				ErrInvalidLiquiditySimulation, i, ev.AmountMinor)
		}
		if ev.Timestamp.IsZero() || ev.Timestamp.Before(winStart) || ev.Timestamp.After(winEnd) {
			return nil, fmt.Errorf("%w: event[%d] timestamp %s outside simulation window [%s, %s]",
				ErrInvalidLiquiditySimulation, i, ev.Timestamp.UTC().Format(time.RFC3339),
				winStart.Format(time.RFC3339), winEnd.Format(time.RFC3339))
		}
		if ev.UETR != "" {
			if err := ValidateUETR(strings.TrimSpace(ev.UETR)); err != nil {
				return nil, fmt.Errorf("%w: event[%d].UETR: %w", ErrInvalidLiquiditySimulation, i, err)
			}
		}

		dir := strings.ToUpper(strings.TrimSpace(ev.Direction))
		cpty := strings.ToUpper(strings.TrimSpace(ev.CounterpartyID))
		_, isDefaulted := defaultedSet[cpty]

		switch dir {
		case "CRDT":
			if cpty != "" && isDefaulted {
				var addOK bool
				defaultedInflowsDropped, addOK = safeAddInt64(defaultedInflowsDropped, ev.AmountMinor)
				if !addOK {
					return nil, ErrArithmeticOverflow
				}
				continue
			}
			effTime := ev.Timestamp.UTC()
			if delayDur > 0 && !ev.IsCentralBank {
				effTime = effTime.Add(delayDur)
			}
			if effTime.After(winEnd) {
				var addOK bool
				delayedDroppedEOD, addOK = safeAddInt64(delayedDroppedEOD, ev.AmountMinor)
				if !addOK {
					return nil, ErrArithmeticOverflow
				}
				continue
			}
			b := getBucket(effTime)
			var addOK bool
			b.inflows, addOK = safeAddInt64(b.inflows, ev.AmountMinor)
			if !addOK {
				return nil, ErrArithmeticOverflow
			}
			totalGrossInflows, addOK = safeAddInt64(totalGrossInflows, ev.AmountMinor)
			if !addOK {
				return nil, ErrArithmeticOverflow
			}

		case "DBIT":
			amt := ev.AmountMinor
			if req.Scenario.OutflowStressBps > 0 && !ev.IsCentralBank && !ev.ExemptFromOutflowStress {
				var err error
				amt, err = scaleMinorByBpsBankers(amt, req.Scenario.OutflowStressBps)
				if err != nil {
					return nil, err
				}
			}
			// PvP protection vs bilateral Herstatt exposure when counterparty defaults:
			//   - PvPProtected == true: synchronized CLS/PvP settlement withholds outbound principal on counterparty default.
			//   - PvPProtected == false: outbound principal is still paid out despite counterparty default (Herstatt exposure).
			if cpty != "" && isDefaulted {
				if ev.PvPProtected {
					var addOK bool
					pvpOutflowsSaved, addOK = safeAddInt64(pvpOutflowsSaved, amt)
					if !addOK {
						return nil, ErrArithmeticOverflow
					}
					continue
				}
				var addOK bool
				herstattExposure, addOK = safeAddInt64(herstattExposure, amt)
				if !addOK {
					return nil, ErrArithmeticOverflow
				}
			}

			b := getBucket(ev.Timestamp.UTC())
			var addOK bool
			b.outflows, addOK = safeAddInt64(b.outflows, amt)
			if !addOK {
				return nil, ErrArithmeticOverflow
			}
			totalGrossOutflows, addOK = safeAddInt64(totalGrossOutflows, amt)
			if !addOK {
				return nil, ErrArithmeticOverflow
			}
			if ev.TimeSpecificObligationFlag {
				b.timeSpecOutflows, addOK = safeAddInt64(b.timeSpecOutflows, amt)
				if !addOK {
					return nil, ErrArithmeticOverflow
				}
				b.timeSpecCount++
				timeSpecTotal, addOK = safeAddInt64(timeSpecTotal, amt)
				if !addOK {
					return nil, ErrArithmeticOverflow
				}
			}

		default:
			return nil, fmt.Errorf("%w: event[%d] invalid direction %q (expected CRDT or DBIT)",
				ErrInvalidLiquiditySimulation, i, ev.Direction)
		}
	}

	keys := make([]int64, 0, len(bucketMap))
	for k := range bucketMap {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })

	var cumNet int64
	var maxUsage int64
	peakUsageTime := winStart

	var floorBreached bool
	var firstBreach *time.Time
	survivalMinutes := fullWindowMinutes

	if openingAvailMinor < req.ReserveFloorMinor {
		floorBreached = true
		tCopy := winStart
		firstBreach = &tCopy
		survivalMinutes = 0
	}

	buckets := make([]IntradayLiquidityBucket, 0, len(keys))
	timeSpecMissed := 0

	for _, k := range keys {
		ba := bucketMap[k]
		netFlow := ba.inflows - ba.outflows
		var addOK bool
		cumNet, addOK = safeAddInt64(cumNet, netFlow)
		if !addOK {
			return nil, ErrArithmeticOverflow
		}
		availBuf, bufOK := safeAddInt64(openingAvailMinor, cumNet)
		if !bufOK {
			return nil, ErrArithmeticOverflow
		}

		if cumNet < 0 {
			usage := -cumNet
			if usage > maxUsage {
				maxUsage = usage
				peakUsageTime = ba.ts
			}
		}

		if availBuf < req.ReserveFloorMinor {
			if !floorBreached {
				floorBreached = true
				tCopy := ba.ts
				firstBreach = &tCopy
				survivalMinutes = int(ba.ts.Sub(winStart) / time.Minute)
			}
			if ba.timeSpecCount > 0 {
				timeSpecMissed += ba.timeSpecCount
			}
		}

		buckets = append(buckets, IntradayLiquidityBucket{
			Timestamp:                  ba.ts,
			GrossInflowsMinor:          ba.inflows,
			GrossOutflowsMinor:         ba.outflows,
			NetFlowMinor:               netFlow,
			CumulativeNetPositionMinor: cumNet,
			AvailableBufferMinor:       availBuf,
			TimeSpecificOutflowsMinor:  ba.timeSpecOutflows,
			TimeSpecificObligations:    ba.timeSpecCount,
		})
	}

	minBuffer := openingAvailMinor - maxUsage
	closingBuffer := openingAvailMinor + cumNet

	denom := maxUsage
	if denom < 1 {
		denom = 1
	}
	covBig := new(big.Int).Quo(
		new(big.Int).Mul(big.NewInt(openingAvailMinor), big.NewInt(10_000)),
		big.NewInt(denom),
	)
	var coverageBps int64
	if covBig.IsInt64() {
		coverageBps = covBig.Int64()
	} else if covBig.Sign() > 0 {
		coverageBps = math.MaxInt64
	} else {
		coverageBps = math.MinInt64
	}

	return &IntradayLiquidityReport{
		ScenarioID:                     strings.TrimSpace(req.Scenario.ScenarioID),
		Currency:                       ccy,
		WindowStart:                    winStart,
		WindowEnd:                      winEnd,
		BucketMinutes:                  bucketMins,
		OpeningNostroReserveMinor:      req.OpeningNostroReserveMinor,
		AvailableCreditLineMinor:       availCreditMinor,
		OpeningAvailableLiquidityMinor: openingAvailMinor,
		ClosingLiquidityBufferMinor:    closingBuffer,
		ReserveFloorMinor:              req.ReserveFloorMinor,
		DailyMaxLiquidityUsageMinor:    maxUsage,
		MinLiquidityBufferMinor:        minBuffer,
		PeakUsageTime:                  peakUsageTime,
		TotalGrossOutflowsMinor:        totalGrossOutflows,
		TotalGrossInflowsMinor:         totalGrossInflows,
		DelayedInflowsDroppedEODMinor:  delayedDroppedEOD,
		DefaultedInflowsDroppedMinor:   defaultedInflowsDropped,
		HerstattExposureMinor:          herstattExposure,
		PvPProtectedOutflowsSavedMinor: pvpOutflowsSaved,
		TimeSpecificTotalMinor:         timeSpecTotal,
		TimeSpecificMissedCount:        timeSpecMissed,
		LiquidityCoverageBps:           coverageBps,
		ReserveFloorBreached:           floorBreached,
		FirstBreachTime:                firstBreach,
		SurvivalHorizonMinutes:         survivalMinutes,
		Buckets:                        buckets,
	}, nil
}

// SimulateNostroIntradayStress executes a BCBS 248 intraday liquidity stress simulation for req.Currency
// seeded automatically from the live Nostro Reserve balance on FXTreasuryDesk plus any pending (PDNG)
// intraday camt.054 notifications within [WindowStart, WindowEnd] and req.Events.
func (d *FXTreasuryDesk) SimulateNostroIntradayStress(req IntradayLiquidityRequest) (*IntradayLiquidityReport, error) {
	ccy := strings.ToUpper(strings.TrimSpace(req.Currency))
	if _, err := CurrencyMinorDigits(ccy); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidLiquiditySimulation, err)
	}

	d.mu.RLock()
	sub, ok := d.subLedgers[ccy]
	if !ok {
		d.mu.RUnlock()
		return nil, fmt.Errorf("%w: currency %s is not configured on desk %s",
			ErrUnsupportedCurrency, ccy, d.cfg.DeskID)
	}
	liveNostroMinor := sub.Balance(FXNostroReserveAccountID(ccy))

	seenKeys := make(map[string]struct{}, len(req.Events)*2)
	for _, ev := range req.Events {
		if id := strings.TrimSpace(ev.EventID); id != "" {
			seenKeys[id] = struct{}{}
		}
		if u := strings.TrimSpace(ev.UETR); u != "" {
			seenKeys[u] = struct{}{}
		}
	}

	mergedEvents := append([]IntradayCashflowEvent(nil), req.Events...)
	var pendingKeys []string
	for k, st := range d.camt054Entries {
		if st.currency == ccy && st.status == "PDNG" {
			pendingKeys = append(pendingKeys, k)
		}
	}
	sort.Strings(pendingKeys)
	for _, k := range pendingKeys {
		st := d.camt054Entries[k]
		if _, dup := seenKeys[st.entryKey]; dup {
			continue
		}
		if st.uetr != "" {
			if _, dup := seenKeys[st.uetr]; dup {
				continue
			}
		}
		ts := st.valueTime.UTC()
		if !req.WindowStart.IsZero() && !req.WindowEnd.IsZero() {
			if ts.Before(req.WindowStart.UTC()) || ts.After(req.WindowEnd.UTC()) {
				continue
			}
		}
		mergedEvents = append(mergedEvents, IntradayCashflowEvent{
			EventID:     "camt054-pdng-" + st.entryKey,
			Timestamp:   ts,
			Currency:    ccy,
			AmountMinor: st.amountMinor,
			Direction:   st.creditDebitInd,
			UETR:        st.uetr,
			Description: st.description,
		})
	}
	d.mu.RUnlock()

	req.Currency = ccy
	req.OpeningNostroReserveMinor = liveNostroMinor
	req.Events = mergedEvents
	return SimulateIntradayLiquidity(req)
}
