package mvc

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/journal"
	"github.com/ericsonweah/rawgo/primitives/ledger"
)

// LedgerManager integrates the standalone Double-Entry Immutable Financial Ledger,
// Chart-of-Accounts, Financial Statements, External Statement Reconciliation,
// NACHA ACH & ISO 20022 (pain.001 / camt.053) Settlement Rails, SCRA 50 U.S.C. § 3937
// & Usury Regulatory Guardrails, Multi-Product Loan Servicing, Merkle-Patricia State Trie,
// and Smart-Contract VM (`primitives/ledger`) with `app.Journal` (`primitives/journal`) and `app.Raft`.
type LedgerManager struct {
	app         *App
	Engine      *ledger.Engine
	Servicer    *ledger.LoanServicer
	Anchors     *journal.LedgerAnchorRegistry
	FileJournal *ledger.FileJournal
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
		app:         a,
		Engine:      eng,
		Servicer:    ledger.NewLoanServicer(),
		Anchors:     journal.NewLedgerAnchorRegistry(),
		FileJournal: fj,
	}
	a.Ledger = mgr
	mgr.registerRoutes()
	return nil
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
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"engine":         "rawgo-double-entry-merkle-patricia-ledger",
			"anchors":        m.Anchors.Anchors(),
			"journal_frames": frames,
		})
	})
}
