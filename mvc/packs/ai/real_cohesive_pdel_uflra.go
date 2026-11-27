package ai

import (
	"fmt"

	"github.com/ericsonweah/rawgo/primitives/gentzen"
	"github.com/ericsonweah/rawgo/primitives/kripke"
	"github.com/ericsonweah/rawgo/primitives/smt"
)

// RealCohesivePDELUFLRARequest configures the Wave 5 Real-Cohesive HoTT + Probabilistic DEL +
// Combined Nelson-Oppen UF+LRA & McCarthy Array SMT policy verification pipeline.
type RealCohesivePDELUFLRARequest struct {
	ProposedSpendMinor int64 `json:"proposed_spend_minor,omitempty"`
	BudgetCapMinor     int64 `json:"budget_cap_minor,omitempty"`
	DepositMinor       int64 `json:"deposit_minor,omitempty"`
}

// RealCohesivePDELUFLRAReport summarizes the end-to-end verification across gentzen v0.6.0,
// kripke v0.5.0, and smt v0.3.0.
type RealCohesivePDELUFLRAReport struct {
	RealCohesive                  gentzen.RealCohesiveReport         `json:"real_cohesive"`
	ProbabilisticDEL              kripke.ProbabilisticDELSuiteReport `json:"probabilistic_del"`
	UFLRASatVerified              bool                               `json:"uflra_sat_verified"`
	UFLRAUnsatNelsonOppenVerified bool                               `json:"uflra_unsat_nelson_oppen_verified"`
	ArrayUFLRASatVerified         bool                               `json:"array_uflra_sat_verified"`
	ArrayUFLRAUnsatVerified       bool                               `json:"array_uflra_unsat_verified"`
	AllChecksPassed               bool                               `json:"all_checks_passed"`
}

// VerifyRealCohesivePDELAndUFLRAGuard composes:
//  1. gentzen.VerifyRealCohesiveSuite() (Shulman 2018 real-cohesive adjoint triple Pi -| flat -| sharp,
//     Pi(Bool) ~= Bool, Pi(I) ~= 1, and no-retraction separation),
//  2. kripke.VerifyProbabilisticDELSuite() (Monty Hall 2/3 vs 1/2 + Glosten-Milgrom Bayesian spread),
//  3. smt.SolveUFLRA (both a model-verified SAT guard and an UNSAT Nelson-Oppen implied-equality
//     EUF <-> LRA instance verified by VerifyUFLRAUnsatCertificate), and
//  4. smt.SolveArrayUFLRA (McCarthy select/store read-over-write SAT model + UNSAT certificate).
func VerifyRealCohesivePDELAndUFLRAGuard(req RealCohesivePDELUFLRARequest) (*RealCohesivePDELUFLRAReport, error) {
	spend := req.ProposedSpendMinor
	if spend <= 0 {
		spend = 2500
	}
	capMinor := req.BudgetCapMinor
	if capMinor <= 0 {
		capMinor = 10000
	}
	if spend > capMinor {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: proposed_spend_minor (%d) exceeds budget_cap_minor (%d)", spend, capMinor)
	}
	deposit := req.DepositMinor
	if deposit <= 0 {
		deposit = 5000
	}

	// 1. Real-Cohesive HoTT suite (Pi -| flat -| sharp, Pi(Bool) ~= Bool, Pi(I) ~= 1, no-retraction).
	rcRep, err := gentzen.VerifyRealCohesiveSuite()
	if err != nil {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: VerifyRealCohesiveSuite failed: %w", err)
	}
	if !rcRep.AllChecksPassed || !rcRep.AdjunctionShapeFlatVerified || !rcRep.AdjunctionFlatSharpCrispVerified ||
		!rcRep.ShapeBoolEquivVerified || !rcRep.ShapeIntervalContractibleVerified {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: incomplete real-cohesive checks: %+v", rcRep)
	}

	// 2. Probabilistic Dynamic Epistemic Logic (Monty Hall 2/3 vs 1/2 + Glosten-Milgrom spread).
	pdelRep, err := kripke.VerifyProbabilisticDELSuite()
	if err != nil {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: VerifyProbabilisticDELSuite failed: %w", err)
	}
	if !pdelRep.AllChecksPassed {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: incomplete PDEL suite checks: %+v", pdelRep)
	}

	// 3a. Combined UF+LRA SAT guard verified by exact rational model evaluation.
	x := smt.UVar("x")
	y := smt.UVar("y")
	satConstraints := []smt.UFLRAConstraint{
		smt.UGe(x, smt.UInt(spend)),
		smt.ULe(x, smt.UInt(capMinor)),
		smt.UEq(x, y),
		smt.UEq(smt.UApp("fee_tier", x), smt.UApp("fee_tier", y)),
	}
	satRes, err := smt.SolveUFLRA(satConstraints)
	if err != nil {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: SolveUFLRA(SAT) failed: %w", err)
	}
	uflraSatOK := satRes.Satisfiable && satRes.CertificateVerified && smt.VerifyUFLRAModel(satConstraints, satRes)
	if !uflraSatOK {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: UFLRA SAT model verification failed")
	}

	// 3b. Combined UF+LRA UNSAT Nelson-Oppen implied-equality instance:
	// LRA forces u == v via u <= v && v <= u, while EUF asserts risk_score(u) + 1 <= risk_score(v) (so risk_score(u) != risk_score(v)).
	u := smt.UVar("u")
	v := smt.UVar("v")
	unsatConstraints := []smt.UFLRAConstraint{
		smt.ULe(u, v),
		smt.ULe(v, u),
		smt.UNeq(smt.UApp("risk_score", u), smt.UApp("risk_score", v)),
	}
	unsatRes, err := smt.SolveUFLRA(unsatConstraints)
	if err != nil {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: SolveUFLRA(UNSAT) failed: %w", err)
	}
	uflraUnsatOK := !unsatRes.Satisfiable &&
		unsatRes.CertificateVerified &&
		unsatRes.UnsatCertificate != nil &&
		smt.VerifyUFLRAUnsatCertificate(unsatConstraints, *unsatRes.UnsatCertificate)
	if !uflraUnsatOK {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: UFLRA Nelson-Oppen UNSAT certificate verification failed")
	}

	// 4a. McCarthy Array + UF + LRA SAT read-over-write instance.
	arrBase := smt.UVar("balances")
	acctA := smt.UVar("acct_a")
	acctB := smt.UVar("acct_b")
	arrUpdated := smt.Store(arrBase, acctA, smt.UAdd(smt.Select(arrBase, acctA), smt.UInt(deposit)))
	arrSatConstraints := []smt.UFLRAConstraint{
		smt.UEq(smt.Select(arrBase, acctA), smt.UInt(1000)),
		smt.UEq(smt.Select(arrBase, acctB), smt.UInt(2000)),
		smt.UNeq(acctA, acctB),
		smt.UEq(smt.Select(arrUpdated, acctA), smt.UInt(1000+deposit)),
		smt.UEq(smt.Select(arrUpdated, acctB), smt.UInt(2000)),
	}
	arrSatRes, err := smt.SolveArrayUFLRA(arrSatConstraints)
	if err != nil {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: SolveArrayUFLRA(SAT) failed: %w", err)
	}
	arrSatOK := arrSatRes.Satisfiable && arrSatRes.CertificateVerified && smt.VerifyArrayUFLRAModel(arrSatConstraints, arrSatRes)
	if !arrSatOK {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: Array+UF+LRA SAT model verification failed")
	}

	// 4b. McCarthy Array + UF + LRA UNSAT read-over-write instance:
	// LRA implies idx1 == idx2, violating select(store(balances, idx1, deposit), idx2) != deposit.
	idx1 := smt.UVar("idx1")
	idx2 := smt.UVar("idx2")
	arrUnsatConstraints := []smt.UFLRAConstraint{
		smt.ULe(idx1, idx2),
		smt.ULe(idx2, idx1),
		smt.UNeq(smt.Select(smt.Store(arrBase, idx1, smt.UInt(deposit)), idx2), smt.UInt(deposit)),
	}
	arrUnsatRes, err := smt.SolveArrayUFLRA(arrUnsatConstraints)
	if err != nil {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: SolveArrayUFLRA(UNSAT) failed: %w", err)
	}
	arrUnsatOK := !arrUnsatRes.Satisfiable &&
		arrUnsatRes.CertificateVerified &&
		arrUnsatRes.UnsatCertificate != nil &&
		smt.VerifyArrayUFLRAUnsatCertificate(arrUnsatConstraints, *arrUnsatRes.UnsatCertificate)
	if !arrUnsatOK {
		return nil, fmt.Errorf("ai/real_cohesive_pdel: Array+UF+LRA UNSAT certificate verification failed")
	}

	return &RealCohesivePDELUFLRAReport{
		RealCohesive:                  rcRep,
		ProbabilisticDEL:              pdelRep,
		UFLRASatVerified:              uflraSatOK,
		UFLRAUnsatNelsonOppenVerified: uflraUnsatOK,
		ArrayUFLRASatVerified:         arrSatOK,
		ArrayUFLRAUnsatVerified:       arrUnsatOK,
		AllChecksPassed:               true,
	}, nil
}
