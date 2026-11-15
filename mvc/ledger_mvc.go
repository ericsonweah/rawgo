package mvc

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/ledger"
)

// LedgerManager integrates the standalone Double-Entry Immutable Financial Ledger,
// Chart-of-Accounts, Financial Statements, External Statement Reconciliation,
// NACHA ACH & ISO 20022 (pain.001 / camt.053 / pacs.008 / pacs.002 / pacs.004) Settlement Rails,
// FedNow/RTP Instant Liquidity Prefunding & Finality (`InstantPaymentRail`), SCRA 50 U.S.C. § 3937
// & Usury Regulatory Guardrails, Multi-Product Loan Servicing, Merkle-Patricia State Trie,
// and Smart-Contract VM (`primitives/ledger`) with `app.Journal` (`primitives/journal`) and `app.Raft`.
type LedgerManager struct {
	app         *App
	Engine      *ledger.Engine
	Servicer    *ledger.LoanServicer
	Anchors     *journal.LedgerAnchorRegistry
	FileJournal *ledger.FileJournal

	railsMu      sync.RWMutex
	instantRails map[string]*ledger.InstantPaymentRail

	fxDesksMu sync.RWMutex
	fxDesks   map[string]*ledger.FXTreasuryDesk
}

func (a *App) configureLedgerIntegration() error {
	eng := ledger.NewEngine()
	var fj *ledger.FileJournal
	if strings.TrimSpace(a.DataDir) != "" {
		ledgerDir := filepath.Join(a.DataDir, "ledger")
		if err := os.MkdirAll(ledgerDir, 0o750); err != nil {
			return err
		}
		journalPath := filepath.Join(ledgerDir, "ledger.wal")
		opened, err := ledger.OpenFileJournal(journalPath)
		if err != nil {
			return err
		}
		replayed, rErr := opened.Replay()
		if rErr != nil {
			_ = opened.Close()
			return rErr
		}
		if replayed != nil {
			eng = replayed
		}
		eng.AttachJournal(opened)
		fj = opened
	}
	mgr := &LedgerManager{
		app:          a,
		Engine:       eng,
		Servicer:     ledger.NewLoanServicer(),
		Anchors:      journal.NewLedgerAnchorRegistry(),
		FileJournal:  fj,
		instantRails: make(map[string]*ledger.InstantPaymentRail),
		fxDesks:      make(map[string]*ledger.FXTreasuryDesk),
	}
	a.Ledger = mgr
	mgr.registerRoutes()
	return nil
}

// RegisterInstantRail constructs and registers a named *ledger.InstantPaymentRail (e.g. "fednow" or "rtp")
// backed by m.Engine and m.Servicer using the exact public primitives/ledger implementation.
func (m *LedgerManager) RegisterInstantRail(name string, cfg ledger.InstantRailConfig) (*ledger.InstantPaymentRail, error) {
	if m == nil || m.Engine == nil {
		return nil, errors.New("mvc/ledger: manager is not initialized")
	}
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(string(cfg.Network)))
	}
	if key == "" {
		key = "default"
	}
	if cfg.Servicer == nil {
		cfg.Servicer = m.Servicer
	}
	rail, err := ledger.NewInstantPaymentRail(m.Engine, cfg)
	if err != nil {
		return nil, err
	}
	m.railsMu.Lock()
	if m.instantRails == nil {
		m.instantRails = make(map[string]*ledger.InstantPaymentRail)
	}
	m.instantRails[key] = rail
	m.railsMu.Unlock()
	return rail, nil
}

// InstantRail looks up a registered *ledger.InstantPaymentRail by name (defaulting to "default" when empty).
func (m *LedgerManager) InstantRail(name string) (*ledger.InstantPaymentRail, bool) {
	if m == nil {
		return nil, false
	}
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		key = "default"
	}
	m.railsMu.RLock()
	rail, ok := m.instantRails[key]
	m.railsMu.RUnlock()
	return rail, ok
}

// RegisterFXTreasuryDesk constructs and registers a multi-currency Nostro/Vostro & Herstatt-safe
// Payment-versus-Payment (PvP) *ledger.FXTreasuryDesk using the exact public primitives/ledger API.
func (m *LedgerManager) RegisterFXTreasuryDesk(name string, cfg ledger.FXTreasuryConfig) (*ledger.FXTreasuryDesk, error) {
	if m == nil {
		return nil, errors.New("mvc/ledger: manager is not initialized")
	}
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(cfg.DeskID))
	}
	if key == "" {
		key = "default"
	}
	desk, err := ledger.NewFXTreasuryDesk(cfg)
	if err != nil {
		return nil, err
	}
	m.fxDesksMu.Lock()
	if m.fxDesks == nil {
		m.fxDesks = make(map[string]*ledger.FXTreasuryDesk)
	}
	m.fxDesks[key] = desk
	m.fxDesksMu.Unlock()
	return desk, nil
}

// FXTreasuryDesk looks up a registered *ledger.FXTreasuryDesk by name (defaulting to "default" when empty).
func (m *LedgerManager) FXTreasuryDesk(name string) (*ledger.FXTreasuryDesk, bool) {
	if m == nil {
		return nil, false
	}
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		key = "default"
	}
	m.fxDesksMu.RLock()
	desk, ok := m.fxDesks[key]
	m.fxDesksMu.RUnlock()
	return desk, ok
}

// Close closes any attached durable ledger FileJournal.
func (m *LedgerManager) Close() error {
	if m == nil || m.FileJournal == nil {
		return nil
	}
	return m.FileJournal.Close()
}

// SealAndAnchorBlock seals all pending double-entry transactions into a Merkle-Patricia Block
// and anchors its StateRoot into the hash-chained `journal.LedgerAnchorRegistry`.
func (m *LedgerManager) SealAndAnchorBlock() (ledger.Block, journal.LedgerBlockAnchor) {
	blk := m.Engine.SealBlock()
	anc := m.Anchors.AnchorBlock(blk.Height, blk.BlockHash, blk.StateRoot)
	return blk, anc
}

func parseOptionalRFC3339(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return ts
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts
	}
	if ts, err := time.Parse("2006-01-02", s); err == nil {
		return ts
	}
	return time.Time{}
}

func (m *LedgerManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/ledger/accounts", func(w http.ResponseWriter, r *http.Request) {
		var spec ledger.AccountSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := m.Engine.RegisterAccount(spec); err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{"ok": true, "account": spec})
	}).Name("ledger.accounts.register")

	m.app.Router.Post("/api/ledger/mint", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			TxID        string `json:"tx_id"`
			AccountID   string `json:"account_id"`
			AmountCents int64  `json:"amount_cents"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		tx, err := m.Engine.Mint(req.TxID, req.AccountID, req.AmountCents)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"transaction": tx,
		})
	})

	m.app.Router.Post("/api/ledger/commit", func(w http.ResponseWriter, r *http.Request) {
		var tx ledger.Transaction
		if err := json.NewDecoder(r.Body).Decode(&tx); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		committed, err := m.Engine.CommitTransaction(tx)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"transaction": committed,
		})
	})

	m.app.Router.Post("/api/ledger/reverse", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OriginalTxID string    `json:"original_tx_id"`
			ReversalTxID string    `json:"reversal_tx_id"`
			Reason       string    `json:"reason"`
			PostedAt     time.Time `json:"posted_at"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		revTx, err := m.Engine.ReverseTransaction(req.OriginalTxID, req.ReversalTxID, req.Reason, req.PostedAt)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "transaction": revTx})
	}).Name("ledger.transactions.reverse")

	m.app.Router.Get("/api/ledger/trial-balance", func(w http.ResponseWriter, r *http.Request) {
		cur := strings.TrimSpace(r.URL.Query().Get("currency"))
		if cur == "" {
			cur = "USD"
		}
		rep, err := m.Engine.TrialBalance(cur)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ledger.statements.trial_balance")

	m.app.Router.Get("/api/ledger/balance-sheet", func(w http.ResponseWriter, r *http.Request) {
		cur := strings.TrimSpace(r.URL.Query().Get("currency"))
		if cur == "" {
			cur = "USD"
		}
		asOf := parseOptionalRFC3339(r.URL.Query().Get("as_of"))
		rep, err := m.Engine.BalanceSheet(cur, asOf)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ledger.statements.balance_sheet")

	m.app.Router.Get("/api/ledger/income-statement", func(w http.ResponseWriter, r *http.Request) {
		cur := strings.TrimSpace(r.URL.Query().Get("currency"))
		if cur == "" {
			cur = "USD"
		}
		from := parseOptionalRFC3339(r.URL.Query().Get("from"))
		to := parseOptionalRFC3339(r.URL.Query().Get("to"))
		rep, err := m.Engine.IncomeStatement(cur, from, to)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ledger.statements.income")

	m.app.Router.Get("/api/ledger/account-statement", func(w http.ResponseWriter, r *http.Request) {
		accID := strings.TrimSpace(r.URL.Query().Get("account_id"))
		from := parseOptionalRFC3339(r.URL.Query().Get("from"))
		to := parseOptionalRFC3339(r.URL.Query().Get("to"))
		rep, err := m.Engine.AccountStatement(accID, from, to)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ledger.statements.account")

	m.app.Router.Post("/api/ledger/reconcile", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			AccountID string                         `json:"account_id"`
			Lines     []ledger.ExternalStatementLine `json:"lines"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rep, err := m.Engine.ReconcileExternalStatement(req.AccountID, req.Lines)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ledger.statements.reconcile")

	m.app.Router.Post("/api/ledger/loans/amortize", func(w http.ResponseWriter, r *http.Request) {
		var spec ledger.FixedLoanSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		sched, err := ledger.GenerateAmortizationSchedule(spec)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, sched)
	}).Name("ledger.loans.amortize")

	m.app.Router.Post("/api/ledger/loans/revolving", func(w http.ResponseWriter, r *http.Request) {
		var cfg ledger.RevolvingCycleConfig
		if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		stmt, err := ledger.SimulateRevolvingCycle(cfg)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, stmt)
	}).Name("ledger.loans.revolving")

	m.app.Router.Post("/api/ledger/loans/arm", func(w http.ResponseWriter, r *http.Request) {
		var spec ledger.ARMLoanSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		sched, err := ledger.GenerateARMSchedule(spec)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, sched)
	}).Name("ledger.loans.arm")

	m.app.Router.Post("/api/ledger/loans/disburse", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Accounts     ledger.LoanLedgerAccounts     `json:"accounts"`
			Disbursement ledger.LoanDisbursementRequest `json:"disbursement"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		tx, err := m.Engine.PostLoanDisbursement(req.Accounts, req.Disbursement)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "transaction": tx})
	}).Name("ledger.loans.disburse")

	m.app.Router.Post("/api/ledger/loans/payment", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Accounts ledger.LoanLedgerAccounts          `json:"accounts"`
			Payment  ledger.LoanPaymentWaterfallRequest `json:"payment"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		receipt, err := m.Engine.PostLoanPaymentWaterfall(req.Accounts, req.Payment)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, receipt)
	}).Name("ledger.loans.payment")

	m.app.Router.Post("/api/ledger/loans/originate", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Spec     ledger.FixedLoanSpec          `json:"spec"`
			Accounts ledger.LoanLedgerAccounts     `json:"accounts"`
			Options  ledger.LoanOriginationOptions `json:"options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		loan, err := m.Servicer.OriginateLoan(m.Engine, req.Spec, req.Accounts, req.Options)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{"ok": true, "loan": loan})
	}).Name("ledger.loans.originate")

	m.app.Router.Post("/api/ledger/loans/bill-collect", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			LoanID      string    `json:"loan_id"`
			ThroughDate time.Time `json:"through_date"`
			TxPrefix    string    `json:"tx_prefix"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		collected, err := m.Servicer.BillAndCollectThrough(m.Engine, req.LoanID, req.ThroughDate, req.TxPrefix)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		loan, _ := m.Servicer.GetLoan(req.LoanID)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                true,
			"periods_collected": collected,
			"loan":              loan,
		})
	}).Name("ledger.loans.bill_collect")

	m.app.Router.Post("/api/ledger/loans/scra", func(w http.ResponseWriter, r *http.Request) {
		var req ledger.SCRAProtectionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, err := ledger.ApplySCRAProtection(m.Engine, m.Servicer, req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, res)
	}).Name("ledger.loans.scra")

	m.app.Router.Post("/api/ledger/loans/validate-caps", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Policy  ledger.RegulatoryCapPolicy   `json:"policy"`
			Request ledger.LoanRegulatoryRequest `json:"request"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rep, err := ledger.ValidateLoanRegulatoryCaps(req.Policy, req.Request)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		status := http.StatusOK
		if !rep.Compliant {
			status = http.StatusUnprocessableEntity
		}
		_ = rawhttp.JSON(w, status, rep)
	}).Name("ledger.loans.validate_caps")

	m.app.Router.Post("/api/ledger/settlement/nacha/encode", func(w http.ResponseWriter, r *http.Request) {
		var file ledger.ACHFile
		if err := json.NewDecoder(r.Body).Decode(&file); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		raw, err := ledger.EncodeNACHA(&file)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if strings.EqualFold(r.URL.Query().Get("format"), "raw") || strings.Contains(r.Header.Get("Accept"), "text/plain") {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(raw))
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"nacha": raw,
			"file":  &file,
		})
	}).Name("ledger.settlement.nacha.encode")

	m.app.Router.Post("/api/ledger/settlement/nacha/parse", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		raw := string(body)
		if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
			var payload struct {
				NACHA string `json:"nacha"`
			}
			if jErr := json.Unmarshal(body, &payload); jErr == nil && payload.NACHA != "" {
				raw = payload.NACHA
			}
		}
		parsed, err := ledger.ParseNACHA(raw)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"file":    parsed,
			"returns": ledger.ExtractACHReturns(parsed),
		})
	}).Name("ledger.settlement.nacha.parse")

	m.app.Router.Post("/api/ledger/settlement/iso20022/pain001", func(w http.ResponseWriter, r *http.Request) {
		var msg ledger.Pain001CreditInitiation
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		xmlBytes, err := ledger.GenerateISO20022Pain001(msg)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if strings.EqualFold(r.URL.Query().Get("format"), "xml") || strings.Contains(r.Header.Get("Accept"), "application/xml") {
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(xmlBytes)
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":  true,
			"xml": string(xmlBytes),
		})
	}).Name("ledger.settlement.iso20022.pain001")

	m.app.Router.Post("/api/ledger/settlement/iso20022/camt053/parse", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		xmlBytes := body
		if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
			var payload struct {
				XML string `json:"xml"`
			}
			if jErr := json.Unmarshal(body, &payload); jErr == nil && payload.XML != "" {
				xmlBytes = []byte(payload.XML)
			}
		}
		stmt, err := ledger.ParseISO20022Camt053(xmlBytes)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"statement": stmt,
		})
	}).Name("ledger.settlement.iso20022.camt053.parse")

	m.app.Router.Post("/api/ledger/settlement/reconcile-run", func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			ledger.SettlementReconciliationRequest
			StatementXML   string `json:"statement_xml,omitempty"`
			ReturnNACHARaw string `json:"return_nacha_raw,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		req := payload.SettlementReconciliationRequest
		if req.Statement == nil && strings.TrimSpace(payload.StatementXML) != "" {
			stmt, err := ledger.ParseISO20022Camt053([]byte(payload.StatementXML))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			req.Statement = stmt
		}
		if req.ReturnACHFile == nil && strings.TrimSpace(payload.ReturnNACHARaw) != "" {
			achFile, err := ledger.ParseNACHA(payload.ReturnNACHARaw)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			req.ReturnACHFile = achFile
		}
		req.Servicer = m.Servicer
		rep, err := ledger.ReconcileSettlementRun(m.Engine, req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, rep)
	}).Name("ledger.settlement.reconcile_run")

	// ISO 20022 Instant Clearing XML Codecs (pacs.008.001.08, pacs.002.001.10, pacs.004.001.09)
	m.app.Router.Post("/api/ledger/settlement/iso20022/pacs008", func(w http.ResponseWriter, r *http.Request) {
		mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if mode == "parse" || strings.Contains(ct, "xml") {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			parsed, err := ledger.ParseISO20022Pacs008(raw)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, parsed)
			return
		}
		var msg ledger.Pacs008CreditTransfer
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		xmlOut, err := ledger.EncodeISO20022Pacs008(msg)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(xmlOut)
	}).Name("ledger.settlement.pacs008")

	m.app.Router.Post("/api/ledger/settlement/iso20022/pacs002", func(w http.ResponseWriter, r *http.Request) {
		mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if mode == "parse" || strings.Contains(ct, "xml") {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			parsed, err := ledger.ParseISO20022Pacs002(raw)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, parsed)
			return
		}
		var rep ledger.Pacs002StatusReport
		if err := json.NewDecoder(r.Body).Decode(&rep); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		xmlOut, err := ledger.EncodeISO20022Pacs002(rep)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(xmlOut)
	}).Name("ledger.settlement.pacs002")

	m.app.Router.Post("/api/ledger/settlement/iso20022/pacs004", func(w http.ResponseWriter, r *http.Request) {
		mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if mode == "parse" || strings.Contains(ct, "xml") {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			parsed, err := ledger.ParseISO20022Pacs004(raw)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, parsed)
			return
		}
		var ret ledger.Pacs004PaymentReturn
		if err := json.NewDecoder(r.Body).Decode(&ret); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		xmlOut, err := ledger.EncodeISO20022Pacs004(ret)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(xmlOut)
	}).Name("ledger.settlement.pacs004")

	// FedNow / RTP Instant Payment Clearing & Liquidity Finality Routes
	m.app.Router.Post("/api/ledger/instant-rails", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name   string                   `json:"name"`
			Config ledger.InstantRailConfig `json:"config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rail, err := m.RegisterInstantRail(req.Name, req.Config)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"ok":       true,
			"snapshot": rail.Snapshot(),
		})
	}).Name("ledger.instant_rails.register")

	m.app.Router.Post("/api/ledger/instant-rails/prefund", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Rail                 string `json:"rail"`
			TxID                 string `json:"tx_id"`
			OperatingCashAccount string `json:"operating_cash_account"`
			AmountMinor          int64  `json:"amount_minor"`
			Timestamp            int64  `json:"timestamp,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rail, ok := m.InstantRail(req.Rail)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "instant rail not registered"})
			return
		}
		if err := rail.FundReserve(req.TxID, req.OperatingCashAccount, req.AmountMinor, req.Timestamp); err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"snapshot": rail.Snapshot(),
		})
	}).Name("ledger.instant_rails.prefund")

	m.app.Router.Post("/api/ledger/instant-rails/outbound", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Rail            string               `json:"rail"`
			CustomerAccount string               `json:"customer_account"`
			MessageID       string               `json:"message_id"`
			SubmittedAt     time.Time            `json:"submitted_at,omitempty"`
			Transaction     ledger.Pacs008TxInfo `json:"transaction"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rail, ok := m.InstantRail(req.Rail)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "instant rail not registered"})
			return
		}
		rec, xmlBytes, err := rail.SubmitOutboundPacs008(req.CustomerAccount, req.Transaction, req.MessageID, req.SubmittedAt)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrInstantConflict) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"record":      rec,
			"pacs008_xml": string(xmlBytes),
			"snapshot":    rail.Snapshot(),
		})
	}).Name("ledger.instant_rails.outbound")

	m.app.Router.Post("/api/ledger/instant-rails/status", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Rail       string                     `json:"rail"`
			Pacs002XML string                     `json:"pacs002_xml,omitempty"`
			Report     *ledger.Pacs002StatusReport `json:"report,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rail, ok := m.InstantRail(req.Rail)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "instant rail not registered"})
			return
		}
		var (
			sum *ledger.InstantTransferSummary
			err error
		)
		if strings.TrimSpace(req.Pacs002XML) != "" {
			sum, err = rail.SettlePacs002XML([]byte(req.Pacs002XML))
		} else {
			sum, err = rail.SettlePacs002Status(req.Report)
		}
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"summary":  sum,
			"snapshot": rail.Snapshot(),
		})
	}).Name("ledger.instant_rails.status")

	m.app.Router.Post("/api/ledger/instant-rails/inbound", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Rail                  string                       `json:"rail"`
			Pacs008XML            string                       `json:"pacs008_xml,omitempty"`
			Transfer              *ledger.Pacs008CreditTransfer `json:"transfer,omitempty"`
			BeneficiaryAccountMap map[string]string            `json:"beneficiary_account_map"`
			ClosedAccounts        map[string]bool              `json:"closed_accounts,omitempty"`
			ReceivedAt            time.Time                    `json:"received_at,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rail, ok := m.InstantRail(req.Rail)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "instant rail not registered"})
			return
		}
		msg := req.Transfer
		if msg == nil && strings.TrimSpace(req.Pacs008XML) != "" {
			parsed, err := ledger.ParseISO20022Pacs008WithLimit([]byte(req.Pacs008XML), rail.EffectiveMaxTxAmountMinor())
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			msg = parsed
		}
		rep, xmlBytes, err := rail.ReceiveInboundPacs008(msg, req.BeneficiaryAccountMap, req.ClosedAccounts, req.ReceivedAt)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"status_report": rep,
			"pacs002_xml":   string(xmlBytes),
			"snapshot":      rail.Snapshot(),
		})
	}).Name("ledger.instant_rails.inbound")

	m.app.Router.Post("/api/ledger/instant-rails/return", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Rail       string                      `json:"rail"`
			Pacs004XML string                      `json:"pacs004_xml,omitempty"`
			Return     *ledger.Pacs004PaymentReturn `json:"return,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		rail, ok := m.InstantRail(req.Rail)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "instant rail not registered"})
			return
		}
		retMsg := req.Return
		if retMsg == nil && strings.TrimSpace(req.Pacs004XML) != "" {
			parsed, err := ledger.ParseISO20022Pacs004([]byte(req.Pacs004XML))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			retMsg = parsed
		}
		sum, err := rail.ProcessPacs004Return(retMsg)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"summary":  sum,
			"snapshot": rail.Snapshot(),
		})
	}).Name("ledger.instant_rails.return")

	m.app.Router.Get("/api/ledger/instant-rails/snapshot", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(r.URL.Query().Get("rail"))
		if name != "" {
			rail, ok := m.InstantRail(name)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "instant rail not registered"})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, rail.Snapshot())
			return
		}
		m.railsMu.RLock()
		snaps := make(map[string]ledger.InstantRailSnapshot, len(m.instantRails))
		for k, rail := range m.instantRails {
			snaps[k] = rail.Snapshot()
		}
		m.railsMu.RUnlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"rails": snaps,
		})
	}).Name("ledger.instant_rails.snapshot")

	m.app.Router.Post("/api/ledger/seal", func(w http.ResponseWriter, r *http.Request) {
		blk, anc := m.SealAndAnchorBlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"block":  blk,
			"anchor": anc,
		})
	})

	m.app.Router.Get("/api/ledger/prove", func(w http.ResponseWriter, r *http.Request) {
		acc := r.URL.Query().Get("account_id")
		proof := m.Engine.ProveAccount(acc)
		verified := ledger.VerifyProof(proof, proof.RootHash)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"balance":  m.Engine.Balance(acc),
			"proof":    proof,
			"verified": verified,
		})
	})

	m.app.Router.Get("/_rawgo/ledger/status", func(w http.ResponseWriter, r *http.Request) {
		frames := 0
		if m.FileJournal != nil {
			frames = m.FileJournal.FrameCount()
		}
		m.fxDesksMu.RLock()
		fxCount := len(m.fxDesks)
		m.fxDesksMu.RUnlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"engine":         "rawgo-double-entry-merkle-patricia-ledger",
			"anchors":        m.Anchors.Anchors(),
			"journal_frames": frames,
			"fx_desks":       fxCount,
		})
	})

	// ISO 20022 pacs.009.001.08 FinancialInstitutionCreditTransferV08 XML Codec
	m.app.Router.Post("/api/ledger/settlement/iso20022/pacs009", func(w http.ResponseWriter, r *http.Request) {
		mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if mode == "parse" || strings.Contains(ct, "xml") {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			xmlBytes := raw
			if strings.Contains(ct, "json") {
				var wrap struct {
					XML string `json:"xml"`
				}
				if jErr := json.Unmarshal(raw, &wrap); jErr == nil && strings.TrimSpace(wrap.XML) != "" {
					xmlBytes = []byte(wrap.XML)
				}
			}
			parsed, err := ledger.ParseISO20022Pacs009(xmlBytes)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, parsed)
			return
		}
		var msg ledger.ISO20022Pacs009Message
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		xmlOut, err := ledger.EncodeISO20022Pacs009(msg)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(xmlOut)
	}).Name("ledger.settlement.pacs009")

	// Multi-Currency FX Treasury & Atomic Payment-versus-Payment (PvP) Endpoints
	m.app.Router.Post("/api/ledger/fx-treasury", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name   string                  `json:"name"`
			Config ledger.FXTreasuryConfig `json:"config"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, err := m.RegisterFXTreasuryDesk(req.Name, req.Config)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"ok":       true,
			"snapshot": desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.register")

	m.app.Router.Post("/api/ledger/fx-treasury/nostro/fund", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk        string    `json:"desk"`
			Currency    string    `json:"currency"`
			AmountMinor int64     `json:"amount_minor"`
			Ref         string    `json:"ref"`
			At          time.Time `json:"at,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		if err := desk.FundNostro(req.Currency, req.AmountMinor, req.Ref, req.At); err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"snapshot": desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.fund_nostro")

	m.app.Router.Post("/api/ledger/fx-treasury/quotes", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk  string         `json:"desk"`
			Quote ledger.FXQuote `json:"quote"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		q, err := desk.CreateQuote(req.Quote)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"ok":    true,
			"quote": q,
		})
	}).Name("ledger.fx_treasury.quotes.create")

	m.app.Router.Post("/api/ledger/fx-treasury/pvp/settle", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk       string                       `json:"desk"`
			Settlement ledger.PvPSettlementRequest  `json:"settlement"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		res, err := desk.ExecutePvPSettlement(req.Settlement)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":                      true,
			"result":                  res,
			"outbound_pacs009_xml":    string(res.OutboundPacs009XML),
			"inbound_pacs009_xml":     string(res.InboundPacs009XML),
			"snapshot":                desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.pvp.settle")

	m.app.Router.Post("/api/ledger/fx-treasury/revalue", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk             string           `json:"desk"`
			RatesToReporting map[string]int64 `json:"rates_to_reporting"`
			At               time.Time        `json:"at,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		rep, err := desk.RevaluePositions(req.RatesToReporting, req.At)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"report": rep,
		})
	}).Name("ledger.fx_treasury.revalue")

	m.app.Router.Get("/api/ledger/fx-treasury/snapshot", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(r.URL.Query().Get("desk"))
		if name != "" {
			desk, ok := m.FXTreasuryDesk(name)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, desk.Snapshot())
			return
		}
		m.fxDesksMu.RLock()
		snaps := make(map[string]ledger.FXTreasurySnapshot, len(m.fxDesks))
		for k, d := range m.fxDesks {
			snaps[k] = d.Snapshot()
		}
		m.fxDesksMu.RUnlock()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"desks": snaps,
		})
	}).Name("ledger.fx_treasury.snapshot")

	m.app.Router.Post("/api/ledger/fx-treasury/camt053/encode", func(w http.ResponseWriter, r *http.Request) {
		var msg ledger.Camt053Message
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		xmlBytes, err := ledger.EncodeISO20022Camt053(&msg)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"camt053_xml": string(xmlBytes),
		})
	}).Name("ledger.fx_treasury.camt053.encode")

	m.app.Router.Post("/api/ledger/fx-treasury/nostro/reconcile", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk       string                       `json:"desk"`
			Camt053XML string                       `json:"camt053_xml,omitempty"`
			Statement  *ledger.Camt053Statement     `json:"statement,omitempty"`
			Options    ledger.NostroReconcileOptions `json:"options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		stmt := req.Statement
		if strings.TrimSpace(req.Camt053XML) != "" {
			parsedMsg, err := ledger.ParseISO20022Camt053Message([]byte(req.Camt053XML))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			if len(parsedMsg.Statements) == 0 {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "camt.053 document contains zero statements"})
				return
			}
			stmt = &parsedMsg.Statements[0]
		}
		rep, err := desk.ReconcileNostroStatement(stmt, req.Options)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrNostroReconcileConflict) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"report":   rep,
			"snapshot": desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.nostro.reconcile")

	m.app.Router.Post("/api/ledger/fx-treasury/camt054/ingest", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk         string                      `json:"desk"`
			Camt054XML   string                      `json:"camt054_xml,omitempty"`
			Notification *ledger.Camt054Notification `json:"notification,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		ntf := req.Notification
		xmlOut := strings.TrimSpace(req.Camt054XML)
		if xmlOut != "" {
			parsed, err := ledger.ParseISO20022Camt054([]byte(xmlOut))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			ntf = parsed
		} else if ntf != nil {
			if encoded, encErr := ledger.EncodeISO20022Camt054(ntf); encErr == nil {
				xmlOut = string(encoded)
			}
		}
		res, err := desk.IngestIntradayCamt054(ntf)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrCamt054Conflict) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"result":      res,
			"camt054_xml": xmlOut,
			"snapshot":    desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.camt054.ingest")

	m.app.Router.Post("/api/ledger/fx-treasury/liquidity/simulate", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk       string                          `json:"desk,omitempty"`
			Simulation ledger.IntradayLiquidityRequest `json:"simulation"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		var (
			rep *ledger.IntradayLiquidityReport
			err error
		)
		if strings.TrimSpace(req.Desk) != "" {
			desk, ok := m.FXTreasuryDesk(req.Desk)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
				return
			}
			rep, err = desk.SimulateNostroIntradayStress(req.Simulation)
		} else {
			rep, err = ledger.SimulateIntradayLiquidity(req.Simulation)
		}
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"report": rep,
		})
	}).Name("ledger.fx_treasury.liquidity.simulate")

	// ISO 20022 colr.003.001.04 MarginCallRequestV04 & colr.004.001.04 MarginCallResponseV04 XML Codecs
	m.app.Router.Post("/api/ledger/settlement/iso20022/colr003", func(w http.ResponseWriter, r *http.Request) {
		mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if mode == "parse" || strings.Contains(ct, "xml") {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			xmlBytes := raw
			if strings.Contains(ct, "json") {
				var wrap struct {
					XML string `json:"xml"`
				}
				if jErr := json.Unmarshal(raw, &wrap); jErr == nil && strings.TrimSpace(wrap.XML) != "" {
					xmlBytes = []byte(wrap.XML)
				}
			}
			parsed, err := ledger.ParseISO20022Colr003(xmlBytes)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, parsed)
			return
		}
		var msg ledger.Colr003MarginCallRequest
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		xmlOut, err := ledger.EncodeISO20022Colr003(&msg)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if strings.EqualFold(r.URL.Query().Get("format"), "json") {
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "colr003_xml": string(xmlOut)})
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(xmlOut)
	}).Name("ledger.settlement.colr003")

	m.app.Router.Post("/api/ledger/settlement/iso20022/colr004", func(w http.ResponseWriter, r *http.Request) {
		mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if mode == "parse" || strings.Contains(ct, "xml") {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			xmlBytes := raw
			if strings.Contains(ct, "json") {
				var wrap struct {
					XML string `json:"xml"`
				}
				if jErr := json.Unmarshal(raw, &wrap); jErr == nil && strings.TrimSpace(wrap.XML) != "" {
					xmlBytes = []byte(wrap.XML)
				}
			}
			parsed, err := ledger.ParseISO20022Colr004(xmlBytes)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, parsed)
			return
		}
		var rsp ledger.Colr004MarginCallResponse
		if err := json.NewDecoder(r.Body).Decode(&rsp); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		xmlOut, err := ledger.EncodeISO20022Colr004(&rsp)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if strings.EqualFold(r.URL.Query().Get("format"), "json") {
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "colr004_xml": string(xmlOut)})
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(xmlOut)
	}).Name("ledger.settlement.colr004")

	// Multilateral FX Obligation Netting & Atomic Nostro Batch Settlement
	m.app.Router.Post("/api/ledger/fx-treasury/netting", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk            string                             `json:"desk,omitempty"`
			Settle          bool                               `json:"settle,omitempty"`
			DeskParticipant string                             `json:"desk_participant,omitempty"`
			SettledAt       time.Time                          `json:"settled_at,omitempty"`
			Request         *ledger.MultilateralNettingRequest `json:"request,omitempty"`
			NettingRunID    string                             `json:"netting_run_id,omitempty"`
			ValueDate       string                             `json:"value_date,omitempty"`
			Obligations     []ledger.NettingObligation         `json:"obligations,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		netReq := ledger.MultilateralNettingRequest{
			NettingRunID: req.NettingRunID,
			ValueDate:    req.ValueDate,
			Obligations:  req.Obligations,
		}
		if req.Request != nil {
			netReq = *req.Request
		}
		rep, err := ledger.ComputeMultilateralNetting(netReq)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if !req.Settle {
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":     true,
				"report": rep,
			})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		settleRes, err := desk.SettleMultilateralNettingBatch(ledger.MultilateralNettingSettlementRequest{
			NettingRunID:    rep.NettingRunID,
			DeskParticipant: req.DeskParticipant,
			Report:          rep,
			SettledAt:       req.SettledAt,
		})
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrNettingIdempotencyConflict) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"report":     rep,
			"settlement": settleRes,
			"snapshot":   desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.netting")

	// ISDA/CSA Variation Margin, Haircut Valuation & Segregated Collateral Endpoints
	m.app.Router.Post("/api/ledger/fx-treasury/csa/agreements", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk      string              `json:"desk"`
			Agreement ledger.CSAAgreement `json:"agreement"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		if err := desk.RegisterCSAAgreement(req.Agreement); err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrDuplicateCSAAgreement) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		saved, _ := desk.GetCSAAgreement(req.Agreement.AgreementID)
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"ok":        true,
			"agreement": saved,
		})
	}).Name("ledger.fx_treasury.csa.register")

	m.app.Router.Post("/api/ledger/fx-treasury/csa/evaluate", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk                string                           `json:"desk,omitempty"`
			AgreementID         string                           `json:"agreement_id,omitempty"`
			MarginCallRequestID string                           `json:"margin_call_request_id,omitempty"`
			PartyABIC           string                           `json:"party_a_bic,omitempty"`
			Valuation           ledger.CSAVariationMarginRequest `json:"valuation"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		vmReq := req.Valuation
		var desk *ledger.FXTreasuryDesk
		if strings.TrimSpace(req.Desk) != "" {
			var ok bool
			desk, ok = m.FXTreasuryDesk(req.Desk)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
				return
			}
		}
		if strings.TrimSpace(vmReq.Agreement.AgreementID) == "" && desk != nil && strings.TrimSpace(req.AgreementID) != "" {
			ag, ok := desk.GetCSAAgreement(req.AgreementID)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "CSA agreement not registered on desk"})
				return
			}
			vmReq.Agreement = ag
		}
		vmRes, err := ledger.EvaluateCSAVariationMargin(vmReq)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		var colrXML string
		var colrMsg *ledger.Colr003MarginCallRequest
		if strings.TrimSpace(req.MarginCallRequestID) != "" {
			partyA := strings.TrimSpace(req.PartyABIC)
			if partyA == "" && desk != nil {
				partyA = desk.Snapshot().InstitutionBIC
			}
			if partyA == "" {
				partyA = "RAWGUS33XXX"
			}
			built, bErr := ledger.BuildColr003FromVariationMargin(req.MarginCallRequestID, vmReq.Agreement, partyA, vmRes, vmReq.ValuationTime)
			if bErr == nil {
				colrMsg = built
				if enc, eErr := ledger.EncodeISO20022Colr003(built); eErr == nil {
					colrXML = string(enc)
				}
			}
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"result":      vmRes,
			"colr003":     colrMsg,
			"colr003_xml": colrXML,
		})
	}).Name("ledger.fx_treasury.csa.evaluate")

	m.app.Router.Post("/api/ledger/fx-treasury/csa/post", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk             string                               `json:"desk"`
			FundCustodyMinor int64                                `json:"fund_custody_minor,omitempty"`
			FundCustodyRef   string                               `json:"fund_custody_ref,omitempty"`
			Transfer         ledger.CSACollateralTransferRequest  `json:"transfer"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		if req.FundCustodyMinor > 0 {
			ccy := strings.TrimSpace(req.Transfer.Currency)
			if ccy == "" {
				if ag, hasAg := desk.GetCSAAgreement(req.Transfer.AgreementID); hasAg {
					ccy = ag.BaseCurrency
				}
			}
			ref := strings.TrimSpace(req.FundCustodyRef)
			if ref == "" {
				ref = "CSA-CUSTODY-FUND-" + req.Transfer.TransferID
			}
			if fErr := desk.FundCustody(ccy, req.FundCustodyMinor, ref, req.Transfer.TransferredAt); fErr != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": fErr.Error()})
				return
			}
		}
		res, err := desk.PostCSACollateral(req.Transfer)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrCSACollateralConflict) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"result":   res,
			"snapshot": desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.csa.post")

	m.app.Router.Post("/api/ledger/fx-treasury/csa/release", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk     string                              `json:"desk"`
			Transfer ledger.CSACollateralTransferRequest `json:"transfer"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		res, err := desk.ReleaseCSACollateral(req.Transfer)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrCSACollateralConflict) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"result":   res,
			"snapshot": desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.csa.release")

	// ISO 20022 camt.056.001.08 FIToFIPaymentCancellationRequestV08 & camt.029.001.09 ResolutionOfInvestigationV09 Codecs
	m.app.Router.Post("/api/ledger/settlement/iso20022/camt056", func(w http.ResponseWriter, r *http.Request) {
		mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if mode == "parse" || strings.Contains(ct, "xml") {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			xmlBytes := raw
			if strings.Contains(ct, "json") {
				var wrap struct {
					XML string `json:"xml"`
				}
				if jErr := json.Unmarshal(raw, &wrap); jErr == nil && strings.TrimSpace(wrap.XML) != "" {
					xmlBytes = []byte(wrap.XML)
				}
			}
			parsed, err := ledger.ParseISO20022Camt056(xmlBytes)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, parsed)
			return
		}
		var msg ledger.FIToFIPaymentCancellationRequestV08
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		xmlOut, err := ledger.EncodeISO20022Camt056(msg)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if strings.EqualFold(r.URL.Query().Get("format"), "json") {
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "camt056_xml": string(xmlOut)})
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(xmlOut)
	}).Name("ledger.settlement.camt056")

	m.app.Router.Post("/api/ledger/settlement/iso20022/camt029", func(w http.ResponseWriter, r *http.Request) {
		mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
		ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
		if mode == "parse" || strings.Contains(ct, "xml") {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			xmlBytes := raw
			if strings.Contains(ct, "json") {
				var wrap struct {
					XML string `json:"xml"`
				}
				if jErr := json.Unmarshal(raw, &wrap); jErr == nil && strings.TrimSpace(wrap.XML) != "" {
					xmlBytes = []byte(wrap.XML)
				}
			}
			parsed, err := ledger.ParseISO20022Camt029(xmlBytes)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, parsed)
			return
		}
		var msg ledger.ResolutionOfInvestigationV09
		if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		xmlOut, err := ledger.EncodeISO20022Camt029(msg)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if strings.EqualFold(r.URL.Query().Get("format"), "json") {
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "camt029_xml": string(xmlOut)})
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(xmlOut)
	}).Name("ledger.settlement.camt029")

	// BCBS-IOSCO UMR Segregated Initial Margin (ISDA SIMM) Endpoints
	m.app.Router.Post("/api/ledger/fx-treasury/umr/agreements", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk      string                       `json:"desk"`
			Agreement ledger.UMRCustodianAgreement `json:"agreement"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		if err := desk.RegisterUMRCustodianAgreement(req.Agreement); err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrDuplicateUMRAgreement) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		saved, _ := desk.GetUMRCustodianAgreement(req.Agreement.AgreementID)
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"ok":        true,
			"agreement": saved,
		})
	}).Name("ledger.fx_treasury.umr.register")

	m.app.Router.Post("/api/ledger/fx-treasury/umr/simm/evaluate", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk        string                             `json:"desk,omitempty"`
			Evaluation  *ledger.UMRMarginEvaluationRequest `json:"evaluation,omitempty"`
			Calculation *ledger.SIMMCalculationRequest     `json:"calculation,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if strings.TrimSpace(req.Desk) != "" && req.Evaluation != nil {
			desk, ok := m.FXTreasuryDesk(req.Desk)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
				return
			}
			res, err := desk.EvaluateUMRInitialMargin(*req.Evaluation)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":     true,
				"result": res,
			})
			return
		}
		if req.Calculation == nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": "either (desk + evaluation) or calculation is required"})
			return
		}
		res, err := ledger.ComputeSIMMInitialMargin(*req.Calculation)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"result": res,
		})
	}).Name("ledger.fx_treasury.umr.simm.evaluate")

	m.app.Router.Post("/api/ledger/fx-treasury/umr/simm/post", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk                    string                               `json:"desk"`
			FundPledgedReserveMinor int64                                `json:"fund_pledged_reserve_minor,omitempty"`
			FundPledgedReserveRef   string                               `json:"fund_pledged_reserve_ref,omitempty"`
			Transfer                ledger.SIMMCollateralTransferRequest `json:"transfer"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		if req.FundPledgedReserveMinor > 0 {
			ref := strings.TrimSpace(req.FundPledgedReserveRef)
			if ref == "" {
				ref = "SIMM-RESERVE-FUND-" + req.Transfer.TransferID
			}
			if fErr := desk.FundSIMMPledgedReserve(req.Transfer.Currency, req.FundPledgedReserveMinor, ref, req.Transfer.TransferredAt); fErr != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": fErr.Error()})
				return
			}
		}
		pos, err := desk.PostInitialMarginSIMM(req.Transfer)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrSIMMTransferConflict) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"position": pos,
			"snapshot": desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.umr.simm.post")

	m.app.Router.Post("/api/ledger/fx-treasury/umr/simm/release", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk     string                               `json:"desk"`
			Transfer ledger.SIMMCollateralTransferRequest `json:"transfer"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		pos, err := desk.ReleaseInitialMarginSIMM(req.Transfer)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrSIMMTransferConflict) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"position": pos,
			"snapshot": desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.umr.simm.release")

	// Correspondent pacs.009 Wire & Stateful ISO 20022 camt.056 / camt.029 Payment Recall Endpoints
	m.app.Router.Post("/api/ledger/fx-treasury/correspondent/pacs009", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk string                          `json:"desk"`
			Wire ledger.CorrespondentWireRequest `json:"wire"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		res, err := desk.SettleCorrespondentPacs009(req.Wire)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"wire":     res,
			"snapshot": desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.correspondent.pacs009")

	m.app.Router.Post("/api/ledger/fx-treasury/recalls/camt056", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk   string                      `json:"desk"`
			Recall ledger.PaymentRecallRequest `json:"recall"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		rec, xmlOut, err := desk.InitiatePaymentRecallCamt056(req.Recall)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrRecallConflict) || errors.Is(err, ledger.ErrDuplicateActiveRecall) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusCreated, map[string]any{
			"ok":          true,
			"recall":      rec,
			"camt056_xml": string(xmlOut),
			"snapshot":    desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.recalls.camt056")

	m.app.Router.Post("/api/ledger/fx-treasury/recalls/camt029", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk       string                                `json:"desk"`
			Resolution ledger.PaymentRecallResolutionRequest `json:"resolution"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		rec, xmlOut, err := desk.ResolvePaymentRecallCamt029(req.Resolution)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrRecallStateConflict) || errors.Is(err, ledger.ErrRecallConflict) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"recall":      rec,
			"camt029_xml": string(xmlOut),
			"snapshot":    desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.recalls.camt029")

	m.app.Router.Get("/api/ledger/fx-treasury/recalls", func(w http.ResponseWriter, r *http.Request) {
		deskName := strings.TrimSpace(r.URL.Query().Get("desk"))
		desk, ok := m.FXTreasuryDesk(deskName)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		recallID := strings.TrimSpace(r.URL.Query().Get("recall_id"))
		if recallID != "" {
			rec, found := desk.GetPaymentRecall(recallID)
			if !found {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "payment recall not found"})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{"ok": true, "recall": rec})
			return
		}
		recalls := desk.ListPaymentRecalls()
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"count":   len(recalls),
			"recalls": recalls,
		})
	}).Name("ledger.fx_treasury.recalls.list")

	// Basel III CRE52 SA-CCR & MAR50 BA-CVA Counterparty Credit Capital + Intraday Liquidity Sweep & camt.052 Endpoints
	m.app.Router.Post("/api/ledger/fx-treasury/capital/saccr", func(w http.ResponseWriter, r *http.Request) {
		var req ledger.SACCRNettingSetRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		res, err := ledger.ComputeSACCRNettingSet(req)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"result": res,
		})
	}).Name("ledger.fx_treasury.capital.saccr")

	m.app.Router.Post("/api/ledger/fx-treasury/capital/ba-cva", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk           string                               `json:"desk,omitempty"`
			DeskEvaluation *ledger.DeskCapitalEvaluationRequest `json:"desk_evaluation,omitempty"`
			BACVA          *ledger.BACVACapitalRequest          `json:"ba_cva,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if strings.TrimSpace(req.Desk) != "" && req.DeskEvaluation != nil {
			desk, ok := m.FXTreasuryDesk(req.Desk)
			if !ok {
				_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
				return
			}
			rep, err := desk.EvaluateDeskCounterpartyCapital(*req.DeskEvaluation)
			if err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
			_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
				"ok":     true,
				"report": rep,
			})
			return
		}
		if req.BACVA == nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": "either (desk + desk_evaluation) or ba_cva is required"})
			return
		}
		res, err := ledger.ComputeBACVACapital(*req.BACVA)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"result": res,
		})
	}).Name("ledger.fx_treasury.capital.ba_cva")

	m.app.Router.Post("/api/ledger/fx-treasury/liquidity-sweep/policy", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk              string                      `json:"desk"`
			Policy            ledger.LiquiditySweepPolicy `json:"policy"`
			FundFacilityMinor int64                       `json:"fund_facility_minor,omitempty"`
			FundFacilityRef   string                      `json:"fund_facility_ref,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		if err := desk.ConfigureLiquiditySweepPolicy(req.Policy); err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		if req.FundFacilityMinor > 0 {
			ref := strings.TrimSpace(req.FundFacilityRef)
			if ref == "" {
				ref = "CB-FACILITY-SEED-" + strings.ToUpper(strings.TrimSpace(req.Policy.Currency))
			}
			if err := desk.FundCentralBankFacility(ref, req.Policy.Currency, req.FundFacilityMinor); err != nil {
				_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
				return
			}
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"policy":   req.Policy,
			"snapshot": desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.liquidity_sweep.policy")

	m.app.Router.Post("/api/ledger/fx-treasury/liquidity-sweep/evaluate", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk     string `json:"desk"`
			Currency string `json:"currency"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		eval, err := desk.EvaluateIntradayLiquiditySweep(req.Currency)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"evaluation": eval,
		})
	}).Name("ledger.fx_treasury.liquidity_sweep.evaluate")

	m.app.Router.Post("/api/ledger/fx-treasury/liquidity-sweep/execute", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Desk  string                                `json:"desk"`
			Sweep ledger.LiquiditySweepExecutionRequest `json:"sweep"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		desk, ok := m.FXTreasuryDesk(req.Desk)
		if !ok {
			_ = rawhttp.JSON(w, http.StatusNotFound, map[string]any{"error": "fx treasury desk not registered"})
			return
		}
		res, err := desk.ExecuteIntradayLiquiditySweep(req.Sweep)
		if err != nil {
			status := http.StatusUnprocessableEntity
			if errors.Is(err, ledger.ErrLiquiditySweepConflict) {
				status = http.StatusConflict
			}
			_ = rawhttp.JSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":          true,
			"result":      res,
			"pacs009_xml": string(res.OutboundPacs009XML),
			"camt052_xml": string(res.IntradayCamt052XML),
			"snapshot":    desk.Snapshot(),
		})
	}).Name("ledger.fx_treasury.liquidity_sweep.execute")
}
