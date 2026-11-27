// Domain MVC Composition: Minimum-Cost/Maximum Flow Scaling, Bit-Parallel Matching & Nonlinear Sequence Acceleration.
package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/ahujaorlinflow"
	"github.com/ericsonweah/rawgo/primitives/ahujaorlinradix"
	"github.com/ericsonweah/rawgo/primitives/allauzenraffinot"
	"github.com/ericsonweah/rawgo/primitives/apostolicobreslauer"
	"github.com/ericsonweah/rawgo/primitives/apostolicopreparata"
	"github.com/ericsonweah/rawgo/primitives/badkobehruns"
	"github.com/ericsonweah/rawgo/primitives/baezayatesgonnet"
	"github.com/ericsonweah/rawgo/primitives/bannaikubica"
	"github.com/ericsonweah/rawgo/primitives/bannaitandem"
	"github.com/ericsonweah/rawgo/primitives/barahonatardos"
	"github.com/ericsonweah/rawgo/primitives/breslauerduel"
	"github.com/ericsonweah/rawgo/primitives/brezinskiepsilon"
	"github.com/ericsonweah/rawgo/primitives/brezinskilevin"
	"github.com/ericsonweah/rawgo/primitives/brezinskitheta"
	"github.com/ericsonweah/rawgo/primitives/brezinskithiele"
	"github.com/ericsonweah/rawgo/primitives/cherkasskyblocking"
	"github.com/ericsonweah/rawgo/primitives/colussihancart"
	"github.com/ericsonweah/rawgo/primitives/commentzwalter"
	"github.com/ericsonweah/rawgo/primitives/crochemoregalil"
	"github.com/ericsonweah/rawgo/primitives/crochemorelecroq"
	"github.com/ericsonweah/rawgo/primitives/crochemoreroutine"
	"github.com/ericsonweah/rawgo/primitives/drummondlevin"
	"github.com/ericsonweah/rawgo/primitives/fordsidi"
	"github.com/ericsonweah/rawgo/primitives/fraenkelsimpson"
	"github.com/ericsonweah/rawgo/primitives/fraenkelsquares"
	"github.com/ericsonweah/rawgo/primitives/gabowscaling"
	"github.com/ericsonweah/rawgo/primitives/galilpark"
	"github.com/ericsonweah/rawgo/primitives/gasieniecgalil"
	"github.com/ericsonweah/rawgo/primitives/goldbergblocking"
	"github.com/ericsonweah/rawgo/primitives/goldbergtarjanradix"
	"github.com/ericsonweah/rawgo/primitives/graggbulirsch"
	"github.com/ericsonweah/rawgo/primitives/homeierjtrans"
	"github.com/ericsonweah/rawgo/primitives/iliopoulosruns"
	"github.com/ericsonweah/rawgo/primitives/karppratt"
	"github.com/ericsonweah/rawgo/primitives/kleincyclecanceling"
	"github.com/ericsonweah/rawgo/primitives/kubicaruns"
	"github.com/ericsonweah/rawgo/primitives/levinutrans"
	"github.com/ericsonweah/rawgo/primitives/levinvtrans"
	"github.com/ericsonweah/rawgo/primitives/levinweniger"
	"github.com/ericsonweah/rawgo/primitives/mainlorentzmax"
	"github.com/ericsonweah/rawgo/primitives/mainlorentzsquares"
	"github.com/ericsonweah/rawgo/primitives/myersbitvector"
	"github.com/ericsonweah/rawgo/primitives/orlinlinmincost"
	"github.com/ericsonweah/rawgo/primitives/orlinscaling"
	"github.com/ericsonweah/rawgo/primitives/outofkilter"
	"github.com/ericsonweah/rawgo/primitives/overholtprocess"
	"github.com/ericsonweah/rawgo/primitives/radoszewskiruns"
	"github.com/ericsonweah/rawgo/primitives/reversefactor"
	"github.com/ericsonweah/rawgo/primitives/sididtrans"
	"github.com/ericsonweah/rawgo/primitives/simonautomaton"
	"github.com/ericsonweah/rawgo/primitives/sleatortarjanflow"
	"github.com/ericsonweah/rawgo/primitives/stoerneville"
	"github.com/ericsonweah/rawgo/primitives/stoyegusfield"
	"github.com/ericsonweah/rawgo/primitives/tardosmincost"
	"github.com/ericsonweah/rawgo/primitives/weintraubcyclecanceling"
	"github.com/ericsonweah/rawgo/primitives/wumanber"
)

// Wave85AssuranceConfig configures in-process MVC verification across Wave 85 (561..564).
type Wave85AssuranceConfig struct {
	BreslauerDuel  breslauerduel.BreslauerDuelSpec
	AhujaOrlinFlow ahujaorlinflow.AhujaOrlinFlowSpec
	BannaiKubica   bannaikubica.BannaiKubicaSpec
	LevinUTrans    levinutrans.LevinUTransSpec
}

// DefaultWave85AssuranceConfig returns canonical equilibrium presets for Wave 85 (561..564).
func DefaultWave85AssuranceConfig() Wave85AssuranceConfig {
	return Wave85AssuranceConfig{
		BreslauerDuel:  breslauerduel.PresetBreslauerDuelSpec("clean_breslauer_colussi_lsm", "mvc-breslauerduel-561"),
		AhujaOrlinFlow: ahujaorlinflow.PresetAhujaOrlinFlowSpec("ahuja_orlin_excess_scaling_optimal", "mvc-ahujaorlinflow-562"),
		BannaiKubica:   bannaikubica.PresetBannaiKubicaSpec("clean_lyndon_tree_runs_traces", "mvc-bannaikubica-563"),
		LevinUTrans:    levinutrans.PresetLevinUTransSpec("levin_tuv_horizon_equilibrium", "mvc-levinutrans-564"),
	}
}

// Wave85AssuranceBundle composes all four Wave 85 standalone RawGo primitives (561..564)
// through their supported public APIs.
type Wave85AssuranceBundle struct {
	HighestOrdinal int                                  `json:"highest_ordinal"`
	BreslauerDuel  *breslauerduel.BreslauerDuelReport   `json:"breslauer_duel"`
	AhujaOrlinFlow *ahujaorlinflow.AhujaOrlinFlowReport `json:"ahuja_orlin_flow"`
	BannaiKubica   *bannaikubica.BannaiKubicaReport     `json:"bannaikubica"`
	LevinUTrans    *levinutrans.LevinUTransReport       `json:"levinutrans"`
	AllPassed      bool                                 `json:"all_passed"`
}

// VerifyWave85Assurance executes all four Wave 85 mathematical certifiers in-process.
func VerifyWave85Assurance(cfg Wave85AssuranceConfig) (*Wave85AssuranceBundle, error) {
	brdRep, err := breslauerduel.CertifyBreslauerDuel(cfg.BreslauerDuel)
	if err != nil {
		return nil, err
	}
	aofRep, err := ahujaorlinflow.CertifyAhujaOrlinFlow(cfg.AhujaOrlinFlow)
	if err != nil {
		return nil, err
	}
	bnkRep, err := bannaikubica.ScanBannaiKubica(cfg.BannaiKubica)
	if err != nil {
		return nil, err
	}
	lvtRep, err := levinutrans.SolveLevinUTrans(cfg.LevinUTrans)
	if err != nil {
		return nil, err
	}
	return &Wave85AssuranceBundle{
		HighestOrdinal: levinutrans.PrimitiveOrdinal,
		BreslauerDuel:  brdRep,
		AhujaOrlinFlow: aofRep,
		BannaiKubica:   bnkRep,
		LevinUTrans:    lvtRep,
		AllPassed:      brdRep.GateBreslauerDuelSafe && aofRep.GateAhujaOrlinFlowSafe && bnkRep.GateBannaiKubicaSafe && lvtRep.GateLevinUTransSafe,
	}, nil
}

// Wave86AssuranceConfig configures in-process MVC verification across Wave 86 (565..568).
type Wave86AssuranceConfig struct {
	GalilPark    galilpark.GalilParkSpec
	GabowScaling gabowscaling.GabowScalingSpec
	BadkobehRuns badkobehruns.BadkobehRunsSpec
	SidiDTrans   sididtrans.SidiDTransSpec
}

// DefaultWave86AssuranceConfig returns canonical equilibrium presets for Wave 86 (565..568).
func DefaultWave86AssuranceConfig() Wave86AssuranceConfig {
	return Wave86AssuranceConfig{
		GalilPark:    galilpark.PresetGalilParkSpec("clean_galilpark_witnessfree_bpf", "mvc-galilpark-565"),
		GabowScaling: gabowscaling.PresetGabowScalingSpec("gabow_bit_scaling_optimal", "mvc-gabowscaling-566"),
		BadkobehRuns: badkobehruns.PresetBadkobehRunsSpec("clean_badkobeh_minsquare_traces", "mvc-badkobehruns-567"),
		SidiDTrans:   sididtrans.PresetSidiDTransSpec("sidi_dm_oscillatory_equilibrium", "mvc-sididtrans-568"),
	}
}

// Wave86AssuranceBundle composes all four Wave 86 standalone RawGo primitives (565..568)
// through their supported public APIs.
type Wave86AssuranceBundle struct {
	HighestOrdinal int                              `json:"highest_ordinal"`
	GalilPark      *galilpark.GalilParkReport       `json:"galil_park"`
	GabowScaling   *gabowscaling.GabowScalingReport `json:"gabow_scaling"`
	BadkobehRuns   *badkobehruns.BadkobehRunsReport `json:"badkobeh_runs"`
	SidiDTrans     *sididtrans.SidiDTransReport     `json:"sidi_dtrans"`
	AllPassed      bool                             `json:"all_passed"`
}

// VerifyWave86Assurance executes all four Wave 86 mathematical certifiers in-process.
func VerifyWave86Assurance(cfg Wave86AssuranceConfig) (*Wave86AssuranceBundle, error) {
	glpRep, err := galilpark.CertifyGalilPark(cfg.GalilPark)
	if err != nil {
		return nil, err
	}
	gbwRep, err := gabowscaling.CertifyGabowScaling(cfg.GabowScaling)
	if err != nil {
		return nil, err
	}
	bdkRep, err := badkobehruns.ScanBadkobehRuns(cfg.BadkobehRuns)
	if err != nil {
		return nil, err
	}
	sddRep, err := sididtrans.SolveSidiDTrans(cfg.SidiDTrans)
	if err != nil {
		return nil, err
	}
	return &Wave86AssuranceBundle{
		HighestOrdinal: sididtrans.PrimitiveOrdinal,
		GalilPark:      glpRep,
		GabowScaling:   gbwRep,
		BadkobehRuns:   bdkRep,
		SidiDTrans:     sddRep,
		AllPassed:      glpRep.GateGalilParkSafe && gbwRep.GateGabowScalingSafe && bdkRep.GateBadkobehRunsSafe && sddRep.GateSidiDTransSafe,
	}, nil
}

// Wave87AssuranceConfig configures in-process MVC verification across Wave 87 (569..572 — Crossing 570!).
type Wave87AssuranceConfig struct {
	CrochemoreGalil   crochemoregalil.CrochemoreGalilSpec
	SleatorTarjanFlow sleatortarjanflow.SleatorTarjanFlowSpec
	IliopoulosRuns    iliopoulosruns.IliopoulosRunsSpec
	BrezinskiThiele   brezinskithiele.BrezinskiThieleSpec
}

// DefaultWave87AssuranceConfig returns canonical equilibrium presets for Wave 87 (569..572).
func DefaultWave87AssuranceConfig() Wave87AssuranceConfig {
	return Wave87AssuranceConfig{
		CrochemoreGalil:   crochemoregalil.PresetCrochemoreGalilSpec("clean_crochemoregalil_sixrussian_lsm", "mvc-crochemoregalil-569"),
		SleatorTarjanFlow: sleatortarjanflow.PresetSleatorTarjanFlowSpec("sleator_tarjan_dynamic_tree_optimal", "mvc-sleatortarjanflow-570"),
		IliopoulosRuns:    iliopoulosruns.PresetIliopoulosRunsSpec("clean_iliopoulos_threesquares_traces", "mvc-iliopoulosruns-571"),
		BrezinskiThiele:   brezinskithiele.PresetBrezinskiThieleSpec("brezinski_thiele_rational_equilibrium", "mvc-brezinskithiele-572"),
	}
}

// Wave87AssuranceBundle composes all four Wave 87 standalone RawGo primitives (569..572 — 570th Milestone!)
// through their supported public APIs.
type Wave87AssuranceBundle struct {
	HighestOrdinal    int                                        `json:"highest_ordinal"`
	CrochemoreGalil   *crochemoregalil.CrochemoreGalilReport     `json:"crochemore_galil"`
	SleatorTarjanFlow *sleatortarjanflow.SleatorTarjanFlowReport `json:"sleator_tarjan_flow"`
	IliopoulosRuns    *iliopoulosruns.IliopoulosRunsReport       `json:"iliopoulos_runs"`
	BrezinskiThiele   *brezinskithiele.BrezinskiThieleReport     `json:"brezinski_thiele"`
	AllPassed         bool                                       `json:"all_passed"`
}

// VerifyWave87Assurance executes all four Wave 87 mathematical certifiers in-process.
func VerifyWave87Assurance(cfg Wave87AssuranceConfig) (*Wave87AssuranceBundle, error) {
	cglRep, err := crochemoregalil.CertifyCrochemoreGalil(cfg.CrochemoreGalil)
	if err != nil {
		return nil, err
	}
	stfRep, err := sleatortarjanflow.CertifySleatorTarjanFlow(cfg.SleatorTarjanFlow)
	if err != nil {
		return nil, err
	}
	ilrRep, err := iliopoulosruns.ScanIliopoulosRuns(cfg.IliopoulosRuns)
	if err != nil {
		return nil, err
	}
	bztRep, err := brezinskithiele.SolveBrezinskiThiele(cfg.BrezinskiThiele)
	if err != nil {
		return nil, err
	}
	return &Wave87AssuranceBundle{
		HighestOrdinal:    brezinskithiele.PrimitiveOrdinal,
		CrochemoreGalil:   cglRep,
		SleatorTarjanFlow: stfRep,
		IliopoulosRuns:    ilrRep,
		BrezinskiThiele:   bztRep,
		AllPassed:         cglRep.GateCrochemoreGalilSafe && stfRep.GateSleatorTarjanSafe && ilrRep.GateIliopoulosRunsSafe && bztRep.GateBrezinskiThieleSafe,
	}, nil
}

// Wave88AssuranceConfig configures in-process MVC verification across Wave 88 (573..576).
type Wave88AssuranceConfig struct {
	GasieniecGalil   gasieniecgalil.GasieniecGalilSpec
	GoldbergBlocking goldbergblocking.GoldbergBlockingSpec
	RadoszewskiRuns  radoszewskiruns.RadoszewskiRunsSpec
	BrezinskiEpsilon brezinskiepsilon.BrezinskiEpsilonSpec
}

// DefaultWave88AssuranceConfig returns canonical equilibrium presets for Wave 88 (573..576).
func DefaultWave88AssuranceConfig() Wave88AssuranceConfig {
	return Wave88AssuranceConfig{
		GasieniecGalil:   gasieniecgalil.PresetGasieniecGalilSpec("clean_gasieniecgalil_kperiod_lsm", "mvc-gasieniecgalil-573"),
		GoldbergBlocking: goldbergblocking.PresetGoldbergBlockingSpec("goldberg_rao_binary_blocking_optimal", "mvc-goldbergblocking-574"),
		RadoszewskiRuns:  radoszewskiruns.PresetRadoszewskiRunsSpec("clean_radoszewski_cubic_free_traces", "mvc-radoszewskiruns-575"),
		BrezinskiEpsilon: brezinskiepsilon.PresetBrezinskiEpsilonSpec("brezinski_vector_epsilon_equilibrium", "mvc-brezinskiepsilon-576"),
	}
}

// Wave88AssuranceBundle composes all four Wave 88 standalone RawGo primitives (573..576)
// through their supported public APIs.
type Wave88AssuranceBundle struct {
	HighestOrdinal   int                                      `json:"highest_ordinal"`
	GasieniecGalil   *gasieniecgalil.GasieniecGalilReport     `json:"gasieniec_galil"`
	GoldbergBlocking *goldbergblocking.GoldbergBlockingReport `json:"goldberg_blocking"`
	RadoszewskiRuns  *radoszewskiruns.RadoszewskiRunsReport   `json:"radoszewski_runs"`
	BrezinskiEpsilon *brezinskiepsilon.BrezinskiEpsilonReport `json:"brezinski_epsilon"`
	AllPassed        bool                                     `json:"all_passed"`
}

// VerifyWave88Assurance executes all four Wave 88 mathematical certifiers in-process.
func VerifyWave88Assurance(cfg Wave88AssuranceConfig) (*Wave88AssuranceBundle, error) {
	gglRep, err := gasieniecgalil.CertifyGasieniecGalil(cfg.GasieniecGalil)
	if err != nil {
		return nil, err
	}
	grbRep, err := goldbergblocking.CertifyGoldbergBlocking(cfg.GoldbergBlocking)
	if err != nil {
		return nil, err
	}
	rdrRep, err := radoszewskiruns.ScanRadoszewskiRuns(cfg.RadoszewskiRuns)
	if err != nil {
		return nil, err
	}
	bzeRep, err := brezinskiepsilon.SolveBrezinskiEpsilon(cfg.BrezinskiEpsilon)
	if err != nil {
		return nil, err
	}
	return &Wave88AssuranceBundle{
		HighestOrdinal:   brezinskiepsilon.PrimitiveOrdinal,
		GasieniecGalil:   gglRep,
		GoldbergBlocking: grbRep,
		RadoszewskiRuns:  rdrRep,
		BrezinskiEpsilon: bzeRep,
		AllPassed:        gglRep.GateGasieniecGalilSafe && grbRep.GateGoldbergBlockingSafe && rdrRep.GateRadoszewskiRunsSafe && bzeRep.GateBrezinskiEpsilonSafe,
	}, nil
}

// Wave89AssuranceConfig configures in-process MVC verification across Wave 89 (577..580 — 580th Milestone!).
type Wave89AssuranceConfig struct {
	KarpPratt          karppratt.KarpPrattSpec
	CherkasskyBlocking cherkasskyblocking.CherkasskyBlockingSpec
	KubicaRuns         kubicaruns.KubicaRunsSpec
	GraggBulirsch      graggbulirsch.GraggBulirschSpec
}

// DefaultWave89AssuranceConfig returns canonical equilibrium presets for Wave 89 (577..580 — 580th Milestone!).
func DefaultWave89AssuranceConfig() Wave89AssuranceConfig {
	return Wave89AssuranceConfig{
		KarpPratt:          karppratt.PresetKarpPrattSpec("clean_karp_pratt_realtime_lsm", "mvc-karppratt-577"),
		CherkasskyBlocking: cherkasskyblocking.PresetCherkasskyBlockingSpec("cherkassky_goldberg_push_relabel_optimal", "mvc-cherkasskyblocking-578"),
		KubicaRuns:         kubicaruns.PresetKubicaRunsSpec("clean_kubica_lyndon_squares_traces", "mvc-kubicaruns-579"),
		GraggBulirsch:      graggbulirsch.PresetGraggBulirschSpec("gragg_bulirsch_stoer_580th_equilibrium", "mvc-graggbulirsch-580"),
	}
}

// Wave89AssuranceBundle composes all four Wave 89 standalone RawGo primitives (577..580 — 580th Milestone!)
// through their supported public APIs.
type Wave89AssuranceBundle struct {
	HighestOrdinal      int                                          `json:"highest_ordinal"`
	Milestone580Reached bool                                         `json:"milestone_580_reached"`
	KarpPratt           *karppratt.KarpPrattReport                   `json:"karp_pratt"`
	CherkasskyBlocking  *cherkasskyblocking.CherkasskyBlockingReport `json:"cherkassky_blocking"`
	KubicaRuns          *kubicaruns.KubicaRunsReport                 `json:"kubica_runs"`
	GraggBulirsch       *graggbulirsch.GraggBulirschReport           `json:"gragg_bulirsch"`
	AllPassed           bool                                         `json:"all_passed"`
}

// VerifyWave89Assurance executes all four Wave 89 mathematical certifiers in-process.
func VerifyWave89Assurance(cfg Wave89AssuranceConfig) (*Wave89AssuranceBundle, error) {
	kprRep, err := karppratt.CertifyKarpPratt(cfg.KarpPratt)
	if err != nil {
		return nil, err
	}
	chkRep, err := cherkasskyblocking.CertifyCherkasskyBlocking(cfg.CherkasskyBlocking)
	if err != nil {
		return nil, err
	}
	kbrRep, err := kubicaruns.ScanKubicaRuns(cfg.KubicaRuns)
	if err != nil {
		return nil, err
	}
	gbsRep, err := graggbulirsch.SolveGraggBulirsch(cfg.GraggBulirsch)
	if err != nil {
		return nil, err
	}
	return &Wave89AssuranceBundle{
		HighestOrdinal:      graggbulirsch.PrimitiveOrdinal,
		Milestone580Reached: gbsRep.Milestone580Reached,
		KarpPratt:           kprRep,
		CherkasskyBlocking:  chkRep,
		KubicaRuns:          kbrRep,
		GraggBulirsch:       gbsRep,
		AllPassed:           kprRep.GateKarpPrattSafe && chkRep.GateCherkasskyBlockingSafe && kbrRep.GateKubicaRunsSafe && gbsRep.GateGraggBulirschSafe,
	}, nil
}

// Wave90AssuranceConfig configures in-process MVC verification across Wave 90 (581..584).
type Wave90AssuranceConfig struct {
	SimonAutomaton  simonautomaton.SimonAutomatonSpec
	OrlinScaling    orlinscaling.OrlinScalingSpec
	FraenkelSquares fraenkelsquares.FraenkelSquaresSpec
	StoerNeville    stoerneville.StoerNevilleSpec
}

// DefaultWave90AssuranceConfig returns canonical equilibrium presets for Wave 90 (581..584).
func DefaultWave90AssuranceConfig() Wave90AssuranceConfig {
	return Wave90AssuranceConfig{
		SimonAutomaton:  simonautomaton.PresetSimonAutomatonSpec("clean_simon_hancart_sparse_lsm", "mvc-simonautomaton-581"),
		OrlinScaling:    orlinscaling.PresetOrlinScalingSpec("orlin_abundant_arc_scaling_optimal", "mvc-orlinscaling-582"),
		FraenkelSquares: fraenkelsquares.PresetFraenkelSquaresSpec("clean_fraenkel_square_free_traces", "mvc-fraenkelsquares-583"),
		StoerNeville:    stoerneville.PresetStoerNevilleSpec("stoer_neville_quadrature_equilibrium", "mvc-stoerneville-584"),
	}
}

// Wave90AssuranceBundle composes all four Wave 90 standalone RawGo primitives (581..584)
// through their supported public APIs.
type Wave90AssuranceBundle struct {
	HighestOrdinal  int                                    `json:"highest_ordinal"`
	SimonAutomaton  *simonautomaton.SimonAutomatonReport   `json:"simon_automaton"`
	OrlinScaling    *orlinscaling.OrlinScalingReport       `json:"orlin_scaling"`
	FraenkelSquares *fraenkelsquares.FraenkelSquaresReport `json:"fraenkel_squares"`
	StoerNeville    *stoerneville.StoerNevilleReport       `json:"stoer_neville"`
	AllPassed       bool                                   `json:"all_passed"`
}

// VerifyWave90Assurance executes all four Wave 90 mathematical certifiers in-process.
func VerifyWave90Assurance(cfg Wave90AssuranceConfig) (*Wave90AssuranceBundle, error) {
	simRep, err := simonautomaton.CertifySimonAutomaton(cfg.SimonAutomaton)
	if err != nil {
		return nil, err
	}
	orlRep, err := orlinscaling.CertifyOrlinScaling(cfg.OrlinScaling)
	if err != nil {
		return nil, err
	}
	frkRep, err := fraenkelsquares.ScanFraenkelSquares(cfg.FraenkelSquares)
	if err != nil {
		return nil, err
	}
	stnRep, err := stoerneville.SolveStoerNeville(cfg.StoerNeville)
	if err != nil {
		return nil, err
	}
	return &Wave90AssuranceBundle{
		HighestOrdinal:  stoerneville.PrimitiveOrdinal,
		SimonAutomaton:  simRep,
		OrlinScaling:    orlRep,
		FraenkelSquares: frkRep,
		StoerNeville:    stnRep,
		AllPassed:       simRep.GateSimonAutomatonSafe && orlRep.GateOrlinScalingSafe && frkRep.GateFraenkelSquaresSafe && stnRep.GateStoerNevilleSafe,
	}, nil
}

// Wave91AssuranceConfig configures in-process MVC verification across Wave 91 (585..588).
type Wave91AssuranceConfig struct {
	CrochemoreLecroq crochemorelecroq.CrochemoreLecroqSpec
	AhujaOrlinRadix  ahujaorlinradix.AhujaOrlinRadixSpec
	BannaiTandem     bannaitandem.BannaiTandemSpec
	LevinWeniger     levinweniger.LevinWenigerSpec
}

// DefaultWave91AssuranceConfig returns canonical equilibrium presets for Wave 91 (585..588).
func DefaultWave91AssuranceConfig() Wave91AssuranceConfig {
	return Wave91AssuranceConfig{
		CrochemoreLecroq: crochemorelecroq.PresetCrochemoreLecroqSpec("clean_crochemore_lecroq_critical_lsm", "mvc-crochemorelecroq-585"),
		AhujaOrlinRadix:  ahujaorlinradix.PresetAhujaOrlinRadixSpec("ahuja_orlin_radix_excess_optimal", "mvc-ahujaorlinradix-586"),
		BannaiTandem:     bannaitandem.PresetBannaiTandemSpec("clean_bannai_tandem_mus_traces", "mvc-bannaitandem-587"),
		LevinWeniger:     levinweniger.PresetLevinWenigerSpec("levin_weniger_delta_equilibrium", "mvc-levinweniger-588"),
	}
}

// Wave91AssuranceBundle composes all four Wave 91 standalone RawGo primitives (585..588)
// through their supported public APIs.
type Wave91AssuranceBundle struct {
	HighestOrdinal   int                                      `json:"highest_ordinal"`
	CrochemoreLecroq *crochemorelecroq.CrochemoreLecroqReport `json:"crochemore_lecroq"`
	AhujaOrlinRadix  *ahujaorlinradix.AhujaOrlinRadixReport   `json:"ahuja_orlin_radix"`
	BannaiTandem     *bannaitandem.BannaiTandemReport         `json:"bannai_tandem"`
	LevinWeniger     *levinweniger.LevinWenigerReport         `json:"levin_weniger"`
	AllPassed        bool                                     `json:"all_passed"`
}

// VerifyWave91Assurance executes all four Wave 91 mathematical certifiers in-process.
func VerifyWave91Assurance(cfg Wave91AssuranceConfig) (*Wave91AssuranceBundle, error) {
	clRep, err := crochemorelecroq.CertifyCrochemoreLecroq(cfg.CrochemoreLecroq)
	if err != nil {
		return nil, err
	}
	aoRep, err := ahujaorlinradix.CertifyAhujaOrlinRadix(cfg.AhujaOrlinRadix)
	if err != nil {
		return nil, err
	}
	btRep, err := bannaitandem.ScanBannaiTandem(cfg.BannaiTandem)
	if err != nil {
		return nil, err
	}
	lwRep, err := levinweniger.SolveLevinWeniger(cfg.LevinWeniger)
	if err != nil {
		return nil, err
	}
	return &Wave91AssuranceBundle{
		HighestOrdinal:   levinweniger.PrimitiveOrdinal,
		CrochemoreLecroq: clRep,
		AhujaOrlinRadix:  aoRep,
		BannaiTandem:     btRep,
		LevinWeniger:     lwRep,
		AllPassed:        clRep.GateCrochemoreLecroqSafe && aoRep.GateAhujaOrlinRadixSafe && btRep.GateBannaiTandemSafe && lwRep.GateLevinWenigerSafe,
	}, nil
}

// Wave92AssuranceConfig configures in-process MVC verification across Wave 92 (589..592 — Crossing 590!).
type Wave92AssuranceConfig struct {
	ColussiHancart      colussihancart.ColussiHancartSpec
	GoldbergTarjanRadix goldbergtarjanradix.GoldbergTarjanRadixSpec
	MainLorentzSquares  mainlorentzsquares.MainLorentzSquaresSpec
	BrezinskiLevin      brezinskilevin.BrezinskiLevinSpec
}

// DefaultWave92AssuranceConfig returns canonical equilibrium presets for Wave 92 (589..592 — Crossing 590!).
func DefaultWave92AssuranceConfig() Wave92AssuranceConfig {
	return Wave92AssuranceConfig{
		ColussiHancart:      colussihancart.PresetColussiHancartSpec("clean_colussi_hancart_partition_lsm", "mvc-colussihancart-589"),
		GoldbergTarjanRadix: goldbergtarjanradix.PresetGoldbergTarjanRadixSpec("goldberg_tarjan_radix_590th_optimal", "mvc-goldbergtarjanradix-590"),
		MainLorentzSquares:  mainlorentzsquares.PresetMainLorentzSquaresSpec("clean_main_lorentz_square_free_traces", "mvc-mainlorentzsquares-591"),
		BrezinskiLevin:      brezinskilevin.PresetBrezinskiLevinSpec("brezinski_e_algorithm_equilibrium", "mvc-brezinskilevin-592"),
	}
}

// Wave92AssuranceBundle composes all four Wave 92 standalone RawGo primitives (589..592 — Crossing 590!)
// through their supported public APIs.
type Wave92AssuranceBundle struct {
	HighestOrdinal      int                                            `json:"highest_ordinal"`
	Milestone590Reached bool                                           `json:"milestone_590_reached"`
	ColussiHancart      *colussihancart.ColussiHancartReport           `json:"colussi_hancart"`
	GoldbergTarjanRadix *goldbergtarjanradix.GoldbergTarjanRadixReport `json:"goldberg_tarjan_radix"`
	MainLorentzSquares  *mainlorentzsquares.MainLorentzSquaresReport   `json:"main_lorentz_squares"`
	BrezinskiLevin      *brezinskilevin.BrezinskiLevinReport           `json:"brezinski_levin"`
	AllPassed           bool                                           `json:"all_passed"`
}

// VerifyWave92Assurance executes all four Wave 92 mathematical certifiers in-process.
func VerifyWave92Assurance(cfg Wave92AssuranceConfig) (*Wave92AssuranceBundle, error) {
	chRep, err := colussihancart.CertifyColussiHancart(cfg.ColussiHancart)
	if err != nil {
		return nil, err
	}
	gtRep, err := goldbergtarjanradix.CertifyGoldbergTarjanRadix(cfg.GoldbergTarjanRadix)
	if err != nil {
		return nil, err
	}
	mlRep, err := mainlorentzsquares.ScanMainLorentzSquares(cfg.MainLorentzSquares)
	if err != nil {
		return nil, err
	}
	blRep, err := brezinskilevin.SolveBrezinskiLevin(cfg.BrezinskiLevin)
	if err != nil {
		return nil, err
	}
	return &Wave92AssuranceBundle{
		HighestOrdinal:      brezinskilevin.PrimitiveOrdinal,
		Milestone590Reached: gtRep.Milestone590Reached,
		ColussiHancart:      chRep,
		GoldbergTarjanRadix: gtRep,
		MainLorentzSquares:  mlRep,
		BrezinskiLevin:      blRep,
		AllPassed:           chRep.GateColussiHancartSafe && gtRep.GateGoldbergTarjanRadixSafe && mlRep.GateMainLorentzSquaresSafe && blRep.GateBrezinskiLevinSafe,
	}, nil
}

// Wave93AssuranceConfig configures in-process MVC verification across Wave 93 (593..596 — 4 Away from 600!).
type Wave93AssuranceConfig struct {
	ReverseFactor       reversefactor.ReverseFactorSpec
	OrlinLinMinCost     orlinlinmincost.OrlinLinMinCostSpec
	ApostolicoPreparata apostolicopreparata.ApostolicoPreparataSpec
	FordSidi            fordsidi.FordSidiSpec
}

// DefaultWave93AssuranceConfig returns canonical equilibrium presets for Wave 93 (593..596).
func DefaultWave93AssuranceConfig() Wave93AssuranceConfig {
	return Wave93AssuranceConfig{
		ReverseFactor:       reversefactor.PresetReverseFactorSpec("clean_reverse_factor_dawg_lsm", "mvc-reversefactor-593"),
		OrlinLinMinCost:     orlinlinmincost.PresetOrlinLinMinCostSpec("orlin_strongly_poly_optimal", "mvc-orlinlinmincost-594"),
		ApostolicoPreparata: apostolicopreparata.PresetApostolicoPreparataSpec("clean_apostolico_preparata_square_free", "mvc-apostolicopreparata-595"),
		FordSidi:            fordsidi.PresetFordSidiSpec("ford_sidi_psi_equilibrium", "mvc-fordsidi-596"),
	}
}

// Wave93AssuranceBundle composes all four Wave 93 standalone RawGo primitives (593..596)
// through their supported public APIs.
type Wave93AssuranceBundle struct {
	HighestOrdinal      int                                            `json:"highest_ordinal"`
	ReverseFactor       *reversefactor.ReverseFactorReport             `json:"reverse_factor"`
	OrlinLinMinCost     *orlinlinmincost.OrlinLinMinCostReport         `json:"orlin_lin_min_cost"`
	ApostolicoPreparata *apostolicopreparata.ApostolicoPreparataReport `json:"apostolico_preparata"`
	FordSidi            *fordsidi.FordSidiReport                       `json:"ford_sidi"`
	AllPassed           bool                                           `json:"all_passed"`
}

// VerifyWave93Assurance executes all four Wave 93 mathematical certifiers in-process.
func VerifyWave93Assurance(cfg Wave93AssuranceConfig) (*Wave93AssuranceBundle, error) {
	rfRep, err := reversefactor.CertifyReverseFactor(cfg.ReverseFactor)
	if err != nil {
		return nil, err
	}
	olRep, err := orlinlinmincost.CertifyOrlinLinMinCost(cfg.OrlinLinMinCost)
	if err != nil {
		return nil, err
	}
	apRep, err := apostolicopreparata.ScanApostolicoPreparata(cfg.ApostolicoPreparata)
	if err != nil {
		return nil, err
	}
	fsRep, err := fordsidi.SolveFordSidi(cfg.FordSidi)
	if err != nil {
		return nil, err
	}
	return &Wave93AssuranceBundle{
		HighestOrdinal:      fordsidi.PrimitiveOrdinal,
		ReverseFactor:       rfRep,
		OrlinLinMinCost:     olRep,
		ApostolicoPreparata: apRep,
		FordSidi:            fsRep,
		AllPassed:           rfRep.GateReverseFactorSafe && olRep.GateOrlinLinMinCostSafe && apRep.GateApostolicoPreparataSafe && fsRep.GateFordSidiSafe,
	}, nil
}

// Wave94AssuranceConfig configures in-process MVC verification across Wave 94
// (597..600 — Crossing the Historic 600-Primitive Milestone!!).
type Wave94AssuranceConfig struct {
	AllauzenRaffinot allauzenraffinot.AllauzenRaffinotSpec
	TardosMinCost    tardosmincost.TardosMinCostSpec
	StoyeGusfield    stoyegusfield.StoyeGusfieldSpec
	BrezinskiTheta   brezinskitheta.BrezinskiThetaSpec
}

// DefaultWave94AssuranceConfig returns canonical equilibrium presets for Wave 94 (597..600).
func DefaultWave94AssuranceConfig() Wave94AssuranceConfig {
	return Wave94AssuranceConfig{
		AllauzenRaffinot: allauzenraffinot.PresetAllauzenRaffinotSpec("clean_bom_factor_oracle", "mvc-allauzenraffinot-597"),
		TardosMinCost:    tardosmincost.PresetTardosMinCostSpec("tardos_strongly_poly_optimal", "mvc-tardosmincost-598"),
		StoyeGusfield:    stoyegusfield.PresetStoyeGusfieldSpec("clean_stoye_gusfield_square_free", "mvc-stoyegusfield-599"),
		BrezinskiTheta:   brezinskitheta.PresetBrezinskiThetaSpec("brezinski_theta_600th_equilibrium", "mvc-brezinskitheta-600"),
	}
}

// Wave94AssuranceBundle composes all four Wave 94 standalone RawGo primitives (597..600)
// through their supported public APIs, celebrating the 600-Primitive Milestone.
type Wave94AssuranceBundle struct {
	HighestOrdinal      int                                      `json:"highest_ordinal"`
	Milestone600Reached bool                                     `json:"milestone_600_reached"`
	MilestoneBanner     string                                   `json:"milestone_banner"`
	AllauzenRaffinot    *allauzenraffinot.AllauzenRaffinotReport `json:"allauzen_raffinot"`
	TardosMinCost       *tardosmincost.TardosMinCostReport       `json:"tardos_min_cost"`
	StoyeGusfield       *stoyegusfield.StoyeGusfieldReport       `json:"stoye_gusfield"`
	BrezinskiTheta      *brezinskitheta.BrezinskiThetaReport     `json:"brezinski_theta"`
	AllPassed           bool                                     `json:"all_passed"`
}

// VerifyWave94Assurance executes all four Wave 94 mathematical certifiers in-process.
func VerifyWave94Assurance(cfg Wave94AssuranceConfig) (*Wave94AssuranceBundle, error) {
	arRep, err := allauzenraffinot.CertifyAllauzenRaffinot(cfg.AllauzenRaffinot)
	if err != nil {
		return nil, err
	}
	tmRep, err := tardosmincost.CertifyTardosMinCost(cfg.TardosMinCost)
	if err != nil {
		return nil, err
	}
	sgRep, err := stoyegusfield.ScanStoyeGusfield(cfg.StoyeGusfield)
	if err != nil {
		return nil, err
	}
	btRep, err := brezinskitheta.SolveBrezinskiTheta(cfg.BrezinskiTheta)
	if err != nil {
		return nil, err
	}
	return &Wave94AssuranceBundle{
		HighestOrdinal:      brezinskitheta.PrimitiveOrdinal,
		Milestone600Reached: btRep.Milestone600Reached && brezinskitheta.PrimitiveOrdinal == 600,
		MilestoneBanner:     btRep.MilestoneBanner,
		AllauzenRaffinot:    arRep,
		TardosMinCost:       tmRep,
		StoyeGusfield:       sgRep,
		BrezinskiTheta:      btRep,
		AllPassed:           arRep.GateAllauzenRaffinotSafe && tmRep.GateTardosMinCostSafe && sgRep.GateStoyeGusfieldSafe && btRep.GateBrezinskiThetaSafe,
	}, nil
}

// Wave95AssuranceConfig configures in-process MVC verification across Wave 95
// (601..604 — Starting the Seventh Hundred Standalone Primitives!).
type Wave95AssuranceConfig struct {
	WuManber            wumanber.WuManberSpec
	OutOfKilter         outofkilter.OutOfKilterSpec
	ApostolicoBreslauer apostolicobreslauer.ApostolicoBreslauerSpec
	OverholtProcess     overholtprocess.OverholtProcessSpec
}

// DefaultWave95AssuranceConfig returns canonical equilibrium presets for Wave 95 (601..604).
func DefaultWave95AssuranceConfig() Wave95AssuranceConfig {
	return Wave95AssuranceConfig{
		WuManber:            wumanber.PresetWuManberSpec("clean_wumanber_block_hash", "mvc-wumanber-601"),
		OutOfKilter:         outofkilter.PresetOutOfKilterSpec("out_of_kilter_primal_dual_optimal", "mvc-outofkilter-602"),
		ApostolicoBreslauer: apostolicobreslauer.PresetApostolicoBreslauerSpec("clean_apostolico_breslauer_square_free", "mvc-apostolicobreslauer-603"),
		OverholtProcess:     overholtprocess.PresetOverholtProcessSpec("overholt_v_equilibrium", "mvc-overholtprocess-604"),
	}
}

// Wave95AssuranceBundle composes all four Wave 95 standalone RawGo primitives (601..604)
// through their supported public APIs.
type Wave95AssuranceBundle struct {
	HighestOrdinal      int                                            `json:"highest_ordinal"`
	WuManber            *wumanber.WuManberReport                       `json:"wu_manber"`
	OutOfKilter         *outofkilter.OutOfKilterReport                 `json:"out_of_kilter"`
	ApostolicoBreslauer *apostolicobreslauer.ApostolicoBreslauerReport `json:"apostolico_breslauer"`
	OverholtProcess     *overholtprocess.OverholtProcessReport         `json:"overholt_process"`
	AllPassed           bool                                           `json:"all_passed"`
}

// VerifyWave95Assurance executes all four Wave 95 mathematical certifiers in-process.
func VerifyWave95Assurance(cfg Wave95AssuranceConfig) (*Wave95AssuranceBundle, error) {
	wmRep, err := wumanber.CertifyWuManber(cfg.WuManber)
	if err != nil {
		return nil, err
	}
	ookRep, err := outofkilter.CertifyOutOfKilter(cfg.OutOfKilter)
	if err != nil {
		return nil, err
	}
	abRep, err := apostolicobreslauer.ScanApostolicoBreslauer(cfg.ApostolicoBreslauer)
	if err != nil {
		return nil, err
	}
	ovRep, err := overholtprocess.SolveOverholtProcess(cfg.OverholtProcess)
	if err != nil {
		return nil, err
	}
	return &Wave95AssuranceBundle{
		HighestOrdinal:      overholtprocess.PrimitiveOrdinal,
		WuManber:            wmRep,
		OutOfKilter:         ookRep,
		ApostolicoBreslauer: abRep,
		OverholtProcess:     ovRep,
		AllPassed:           wmRep.GateWuManberSafe && ookRep.GateOutOfKilterSafe && abRep.GateApostolicoBreslauerSafe && ovRep.GateOverholtProcessSafe,
	}, nil
}

// Wave96AssuranceConfig configures in-process MVC verification across Wave 96
// (605..608 Standalone Primitives).
type Wave96AssuranceConfig struct {
	CommentzWalter      commentzwalter.CommentzWalterSpec
	KleinCycleCanceling kleincyclecanceling.KleinCycleCancelingSpec
	CrochemoreRoutine   crochemoreroutine.CrochemoreRoutineSpec
	LevinVTrans         levinvtrans.LevinVSpec
}

// DefaultWave96AssuranceConfig returns canonical equilibrium presets for Wave 96 (605..608).
func DefaultWave96AssuranceConfig() Wave96AssuranceConfig {
	return Wave96AssuranceConfig{
		CommentzWalter:      commentzwalter.PresetCommentzWalterSpec("clean_commentzwalter_reversed_trie", "mvc-commentzwalter-605"),
		KleinCycleCanceling: kleincyclecanceling.PresetKleinCycleCancelingSpec("clean_klein_primal_optimal", "mvc-klein-606"),
		CrochemoreRoutine:   crochemoreroutine.PresetCrochemoreRoutineSpec("clean_crochemore_square_free", "mvc-crochemore-607"),
		LevinVTrans:         levinvtrans.PresetLevinVSpec("levin_v_equilibrium", "mvc-levinv-608"),
	}
}

// Wave96AssuranceBundle composes all four Wave 96 standalone RawGo primitives (605..608)
// through their supported public APIs.
type Wave96AssuranceBundle struct {
	HighestOrdinal           int                                            `json:"highest_ordinal"`
	GeometricKernelCertified bool                                           `json:"geometric_kernel_certified"`
	CommentzWalter           *commentzwalter.CommentzWalterReport           `json:"commentz_walter"`
	KleinCycleCanceling      *kleincyclecanceling.KleinCycleCancelingReport `json:"klein_cycle_canceling"`
	CrochemoreRoutine        *crochemoreroutine.CrochemoreRoutineReport     `json:"crochemore_routine"`
	LevinVTrans              *levinvtrans.LevinVReport                      `json:"levin_v_trans"`
	AllPassed                bool                                           `json:"all_passed"`
}

// VerifyWave96Assurance executes all four Wave 96 mathematical certifiers in-process.
func VerifyWave96Assurance(cfg Wave96AssuranceConfig) (*Wave96AssuranceBundle, error) {
	cwRep, err := commentzwalter.CertifyCommentzWalter(cfg.CommentzWalter)
	if err != nil {
		return nil, err
	}
	kcRep, err := kleincyclecanceling.CertifyKleinCycleCanceling(cfg.KleinCycleCanceling)
	if err != nil {
		return nil, err
	}
	crRep, err := crochemoreroutine.ScanCrochemoreRoutine(cfg.CrochemoreRoutine)
	if err != nil {
		return nil, err
	}
	lvRep, err := levinvtrans.SolveLevinV(cfg.LevinVTrans)
	if err != nil {
		return nil, err
	}
	return &Wave96AssuranceBundle{
		HighestOrdinal:           levinvtrans.PrimitiveOrdinal,
		GeometricKernelCertified: lvRep.GeometricKernelCertified,
		CommentzWalter:           cwRep,
		KleinCycleCanceling:      kcRep,
		CrochemoreRoutine:        crRep,
		LevinVTrans:              lvRep,
		AllPassed:                cwRep.GateCommentzWalterSafe && kcRep.GateKleinCycleSafe && crRep.GateCrochemoreRoutineSafe && lvRep.GateLevinVSafe,
	}, nil
}

// Wave97AssuranceConfig configures in-process MVC verification across Wave 97
// (609..612 Standalone Primitives).
type Wave97AssuranceConfig struct {
	BaezaYatesGonnet baezayatesgonnet.BaezaYatesGonnetSpec
	BarahonaTardos   barahonatardos.BarahonaTardosSpec
	MainLorentzMax   mainlorentzmax.MainLorentzMaxSpec
	DrummondLevin    drummondlevin.DrummondLevinSpec
}

// DefaultWave97AssuranceConfig returns canonical equilibrium presets for Wave 97 (609..612).
func DefaultWave97AssuranceConfig() Wave97AssuranceConfig {
	return Wave97AssuranceConfig{
		BaezaYatesGonnet: baezayatesgonnet.PresetBaezaYatesGonnetSpec("clean_baezayates_shiftor_bitap", "mvc-baezayates-609"),
		BarahonaTardos:   barahonatardos.PresetBarahonaTardosSpec("clean_barahonatardos_optimal", "mvc-barahonatardos-610"),
		MainLorentzMax:   mainlorentzmax.PresetMainLorentzMaxSpec("clean_mainlorentz_run_free", "mvc-mainlorentzmax-611"),
		DrummondLevin:    drummondlevin.PresetDrummondLevinSpec("drummond_levin_equilibrium", "mvc-drummondlevin-612"),
	}
}

// Wave97AssuranceBundle composes all four Wave 97 standalone RawGo primitives (609..612)
// through their supported public APIs.
type Wave97AssuranceBundle struct {
	HighestOrdinal            int                                      `json:"highest_ordinal"`
	PolynomialKernelCertified bool                                     `json:"polynomial_kernel_certified"`
	BaezaYatesGonnet          *baezayatesgonnet.BaezaYatesGonnetReport `json:"baeza_yates_gonnet"`
	BarahonaTardos            *barahonatardos.BarahonaTardosReport     `json:"barahona_tardos"`
	MainLorentzMax            *mainlorentzmax.MainLorentzMaxReport     `json:"main_lorentz_max"`
	DrummondLevin             *drummondlevin.DrummondLevinReport       `json:"drummond_levin"`
	AllPassed                 bool                                     `json:"all_passed"`
}

// VerifyWave97Assurance executes all four Wave 97 mathematical certifiers in-process.
func VerifyWave97Assurance(cfg Wave97AssuranceConfig) (*Wave97AssuranceBundle, error) {
	byRep, err := baezayatesgonnet.CertifyBaezaYatesGonnet(cfg.BaezaYatesGonnet)
	if err != nil {
		return nil, err
	}
	btRep, err := barahonatardos.CertifyBarahonaTardos(cfg.BarahonaTardos)
	if err != nil {
		return nil, err
	}
	mlRep, err := mainlorentzmax.ScanMainLorentzMax(cfg.MainLorentzMax)
	if err != nil {
		return nil, err
	}
	dlRep, err := drummondlevin.SolveDrummondLevin(cfg.DrummondLevin)
	if err != nil {
		return nil, err
	}
	return &Wave97AssuranceBundle{
		HighestOrdinal:            drummondlevin.PrimitiveOrdinal,
		PolynomialKernelCertified: dlRep.PolynomialKernelCertified,
		BaezaYatesGonnet:          byRep,
		BarahonaTardos:            btRep,
		MainLorentzMax:            mlRep,
		DrummondLevin:             dlRep,
		AllPassed:                 byRep.GateBaezaYatesSafe && btRep.GateBarahonaTardosSafe && mlRep.GateMainLorentzMaxSafe && dlRep.GateDrummondLevinSafe,
	}, nil
}

// Wave98AssuranceConfig configures in-process MVC verification across Wave 98
// (613..616 Standalone Primitives).
type Wave98AssuranceConfig struct {
	MyersBitVector          myersbitvector.MyersBitVectorSpec
	WeintraubCycleCanceling weintraubcyclecanceling.WeintraubCycleSpec
	FraenkelSimpson         fraenkelsimpson.FraenkelSimpsonSpec
	HomeierJTrans           homeierjtrans.HomeierJSpec
}

// DefaultWave98AssuranceConfig returns canonical equilibrium presets for Wave 98 (613..616).
func DefaultWave98AssuranceConfig() Wave98AssuranceConfig {
	return Wave98AssuranceConfig{
		MyersBitVector:          myersbitvector.PresetMyersBitVectorSpec("clean_myers_levenshtein_bitvector", "mvc-myers-613"),
		WeintraubCycleCanceling: weintraubcyclecanceling.PresetWeintraubCycleSpec("clean_weintraub_assignment_optimal", "mvc-weintraub-614"),
		FraenkelSimpson:         fraenkelsimpson.PresetFraenkelSimpsonSpec("clean_fraenkelsimpson_square_free", "mvc-fraenkelsimpson-615"),
		HomeierJTrans:           homeierjtrans.PresetHomeierJSpec("homeier_j_equilibrium", "mvc-homeierj-616"),
	}
}

// Wave98AssuranceBundle composes all four Wave 98 standalone RawGo primitives (613..616)
// through their supported public APIs.
type Wave98AssuranceBundle struct {
	HighestOrdinal          int                                           `json:"highest_ordinal"`
	DividedDiffCertified    bool                                          `json:"divided_diff_certified"`
	MyersBitVector          *myersbitvector.MyersBitVectorReport          `json:"myers_bit_vector"`
	WeintraubCycleCanceling *weintraubcyclecanceling.WeintraubCycleReport `json:"weintraub_cycle_canceling"`
	FraenkelSimpson         *fraenkelsimpson.FraenkelSimpsonReport        `json:"fraenkel_simpson"`
	HomeierJTrans           *homeierjtrans.HomeierJReport                 `json:"homeier_j_trans"`
	AllPassed               bool                                          `json:"all_passed"`
}

// VerifyWave98Assurance executes all four Wave 98 mathematical certifiers in-process.
func VerifyWave98Assurance(cfg Wave98AssuranceConfig) (*Wave98AssuranceBundle, error) {
	mbRep, err := myersbitvector.CertifyMyersBitVector(cfg.MyersBitVector)
	if err != nil {
		return nil, err
	}
	wcRep, err := weintraubcyclecanceling.CertifyWeintraubCycle(cfg.WeintraubCycleCanceling)
	if err != nil {
		return nil, err
	}
	fsRep, err := fraenkelsimpson.ScanFraenkelSimpson(cfg.FraenkelSimpson)
	if err != nil {
		return nil, err
	}
	hjRep, err := homeierjtrans.SolveHomeierJ(cfg.HomeierJTrans)
	if err != nil {
		return nil, err
	}
	return &Wave98AssuranceBundle{
		HighestOrdinal:          homeierjtrans.PrimitiveOrdinal,
		DividedDiffCertified:    hjRep.DividedDiffCertified,
		MyersBitVector:          mbRep,
		WeintraubCycleCanceling: wcRep,
		FraenkelSimpson:         fsRep,
		HomeierJTrans:           hjRep,
		AllPassed:               mbRep.GateMyersSafe && wcRep.GateWeintraubSafe && fsRep.GateFraenkelSimpsonSafe && hjRep.GateHomeierJSafe,
	}, nil
}
