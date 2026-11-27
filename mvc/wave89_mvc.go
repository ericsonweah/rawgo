package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/cherkasskyblocking"
	"github.com/ericsonweah/rawgo/primitives/graggbulirsch"
	"github.com/ericsonweah/rawgo/primitives/karppratt"
	"github.com/ericsonweah/rawgo/primitives/kubicaruns"
)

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
	HighestOrdinal      int                                           `json:"highest_ordinal"`
	Milestone580Reached bool                                          `json:"milestone_580_reached"`
	KarpPratt           *karppratt.KarpPrattReport                    `json:"karp_pratt"`
	CherkasskyBlocking  *cherkasskyblocking.CherkasskyBlockingReport  `json:"cherkassky_blocking"`
	KubicaRuns          *kubicaruns.KubicaRunsReport                  `json:"kubica_runs"`
	GraggBulirsch       *graggbulirsch.GraggBulirschReport            `json:"gragg_bulirsch"`
	AllPassed           bool                                          `json:"all_passed"`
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
