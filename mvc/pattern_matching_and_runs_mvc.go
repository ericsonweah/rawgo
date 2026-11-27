// Domain MVC Composition: Exact/Approximate Stringology, Periodic Runs Combinatorics & Network Flow Assurance (Part I).
package mvc

import (
	"github.com/ericsonweah/rawgo/primitives/aaa"
	"github.com/ericsonweah/rawgo/primitives/apostolicogiancarlo"
	"github.com/ericsonweah/rawgo/primitives/bannai"
	"github.com/ericsonweah/rawgo/primitives/bannaistirling"
	"github.com/ericsonweah/rawgo/primitives/berryravindran"
	"github.com/ericsonweah/rawgo/primitives/booth"
	"github.com/ericsonweah/rawgo/primitives/borwein"
	"github.com/ericsonweah/rawgo/primitives/breslauercolussimignosi"
	"github.com/ericsonweah/rawgo/primitives/brezinshanks"
	"github.com/ericsonweah/rawgo/primitives/bulirschstoer"
	"github.com/ericsonweah/rawgo/primitives/cheriyanflow"
	"github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg"
	"github.com/ericsonweah/rawgo/primitives/coleduel"
	"github.com/ericsonweah/rawgo/primitives/colussigalil"
	"github.com/ericsonweah/rawgo/primitives/crochemore"
	"github.com/ericsonweah/rawgo/primitives/crochemoreiliopoulos"
	"github.com/ericsonweah/rawgo/primitives/crochemoreriposta"
	"github.com/ericsonweah/rawgo/primitives/crochemorerytter"
	"github.com/ericsonweah/rawgo/primitives/deolindalyndon"
	"github.com/ericsonweah/rawgo/primitives/fjs"
	"github.com/ericsonweah/rawgo/primitives/floaterhormann"
	"github.com/ericsonweah/rawgo/primitives/franeksmyth"
	"github.com/ericsonweah/rawgo/primitives/gabowmincut"
	"github.com/ericsonweah/rawgo/primitives/galilamir"
	"github.com/ericsonweah/rawgo/primitives/goldbergrao"
	"github.com/ericsonweah/rawgo/primitives/goldbergtarjan"
	"github.com/ericsonweah/rawgo/primitives/gusfield"
	"github.com/ericsonweah/rawgo/primitives/gusfieldtandem"
	"github.com/ericsonweah/rawgo/primitives/homeier"
	"github.com/ericsonweah/rawgo/primitives/jeuring"
	"github.com/ericsonweah/rawgo/primitives/kargerstein"
	"github.com/ericsonweah/rawgo/primitives/karpmillerrosenberg"
	"github.com/ericsonweah/rawgo/primitives/karzanovflow"
	"github.com/ericsonweah/rawgo/primitives/kingrao"
	"github.com/ericsonweah/rawgo/primitives/kolpakovkucherov"
	"github.com/ericsonweah/rawgo/primitives/kolpakovruns"
	"github.com/ericsonweah/rawgo/primitives/levinu"
	"github.com/ericsonweah/rawgo/primitives/levinutransform"
	"github.com/ericsonweah/rawgo/primitives/lubkinw"
	"github.com/ericsonweah/rawgo/primitives/mainlorentzruns"
	"github.com/ericsonweah/rawgo/primitives/matula"
	"github.com/ericsonweah/rawgo/primitives/mkmflow"
	"github.com/ericsonweah/rawgo/primitives/nagamochiibaraki"
	"github.com/ericsonweah/rawgo/primitives/orlinmaxflow"
	"github.com/ericsonweah/rawgo/primitives/padbergrao"
	"github.com/ericsonweah/rawgo/primitives/preflowpush"
	"github.com/ericsonweah/rawgo/primitives/remez"
	"github.com/ericsonweah/rawgo/primitives/reversecolussi"
	"github.com/ericsonweah/rawgo/primitives/shiloachvishkin"
	"github.com/ericsonweah/rawgo/primitives/sidiw"
	"github.com/ericsonweah/rawgo/primitives/smithsearch"
	"github.com/ericsonweah/rawgo/primitives/smythrun"
	"github.com/ericsonweah/rawgo/primitives/thiele"
	"github.com/ericsonweah/rawgo/primitives/tunedbm"
	"github.com/ericsonweah/rawgo/primitives/twoalphabet"
	"github.com/ericsonweah/rawgo/primitives/vishkinwitness"
	"github.com/ericsonweah/rawgo/primitives/weniger"
	"github.com/ericsonweah/rawgo/primitives/wynnepsilon"
	"github.com/ericsonweah/rawgo/primitives/wynnrho"
	"github.com/ericsonweah/rawgo/primitives/zhutakaoka"
)

// Wave70AssuranceBundle composes all four Wave 70 standalone RawGo primitives (501..504)
// through their public APIs, opening the 500+ Era.
type Wave70AssuranceBundle struct {
	HighestOrdinal int                            `json:"highest_ordinal"`
	SmithSearch    *smithsearch.SmithSearchReport `json:"smithsearch"`
	KargerStein    *kargerstein.KargerSteinReport `json:"kargerstein"`
	Crochemore     *crochemore.CrochemoreReport   `json:"crochemore"`
	Remez          *remez.RemezReport             `json:"remez"`
	AllPassed      bool                           `json:"all_passed"`
}

// VerifyWave70Assurance executes all four Wave 70 mathematical certifiers in-process.
func VerifyWave70Assurance(
	smSpec smithsearch.SmithSearchSpec,
	ksSpec kargerstein.KargerSteinSpec,
	crSpec crochemore.CrochemoreSpec,
	rmSpec remez.RemezSpec,
) (*Wave70AssuranceBundle, error) {
	smRep, err := smithsearch.CertifySmithSearch(smSpec)
	if err != nil {
		return nil, err
	}
	ksRep, err := kargerstein.CertifyKargerStein(ksSpec)
	if err != nil {
		return nil, err
	}
	crRep, err := crochemore.ScanCrochemore(crSpec)
	if err != nil {
		return nil, err
	}
	rmRep, err := remez.SolveRemez(rmSpec)
	if err != nil {
		return nil, err
	}
	return &Wave70AssuranceBundle{
		HighestOrdinal: remez.PrimitiveOrdinal,
		SmithSearch:    smRep,
		KargerStein:    ksRep,
		Crochemore:     crRep,
		Remez:          rmRep,
		AllPassed:      smRep.GateSmithSafe && ksRep.GateKargerSteinSafe && crRep.GateCrochemoreSafe && rmRep.GateRemezSafe,
	}, nil
}

// Wave71AssuranceBundle composes all four Wave 71 standalone RawGo primitives (505..508)
// through their public APIs.
type Wave71AssuranceBundle struct {
	HighestOrdinal   int                                  `json:"highest_ordinal"`
	BerryRavindran   *berryravindran.BerryRavindranReport `json:"berryravindran"`
	Gusfield         *gusfield.GusfieldReport             `json:"gusfield"`
	KolpakovKucherov *kolpakovkucherov.KolpakovReport     `json:"kolpakovkucherov"`
	FloaterHormann   *floaterhormann.FloaterHormannReport `json:"floaterhormann"`
	AllPassed        bool                                 `json:"all_passed"`
}

// VerifyWave71Assurance executes all four Wave 71 mathematical certifiers in-process.
func VerifyWave71Assurance(
	brSpec berryravindran.BerryRavindranSpec,
	gfSpec gusfield.GusfieldSpec,
	kkSpec kolpakovkucherov.KolpakovSpec,
	fhSpec floaterhormann.FloaterHormannSpec,
) (*Wave71AssuranceBundle, error) {
	brRep, err := berryravindran.CertifyBerryRavindran(brSpec)
	if err != nil {
		return nil, err
	}
	gfRep, err := gusfield.CertifyGusfield(gfSpec)
	if err != nil {
		return nil, err
	}
	kkRep, err := kolpakovkucherov.ScanKolpakovKucherov(kkSpec)
	if err != nil {
		return nil, err
	}
	fhRep, err := floaterhormann.SolveFloaterHormann(fhSpec)
	if err != nil {
		return nil, err
	}
	return &Wave71AssuranceBundle{
		HighestOrdinal:   floaterhormann.PrimitiveOrdinal,
		BerryRavindran:   brRep,
		Gusfield:         gfRep,
		KolpakovKucherov: kkRep,
		FloaterHormann:   fhRep,
		AllPassed:        brRep.GateBerryRavindranSafe && gfRep.GateGusfieldSafe && kkRep.GateKolpakovSafe && fhRep.GateFloaterHormannSafe,
	}, nil
}

// Wave72AssuranceBundle composes all four Wave 72 standalone RawGo primitives (509..512)
// through their public APIs.
type Wave72AssuranceBundle struct {
	HighestOrdinal int                                  `json:"highest_ordinal"`
	ZhuTakaoka     *zhutakaoka.ZhuTakaokaReport         `json:"zhutakaoka"`
	GoldbergTarjan *goldbergtarjan.GoldbergTarjanReport `json:"goldbergtarjan"`
	Bannai         *bannai.BannaiReport                 `json:"bannai"`
	AAA            *aaa.AAAReport                       `json:"aaa"`
	AllPassed      bool                                 `json:"all_passed"`
}

// VerifyWave72Assurance executes all four Wave 72 mathematical certifiers in-process.
func VerifyWave72Assurance(
	ztSpec zhutakaoka.ZhuTakaokaSpec,
	gtSpec goldbergtarjan.GoldbergTarjanSpec,
	bnSpec bannai.BannaiSpec,
	aaaSpec aaa.AAASpec,
) (*Wave72AssuranceBundle, error) {
	ztRep, err := zhutakaoka.CertifyZhuTakaoka(ztSpec)
	if err != nil {
		return nil, err
	}
	gtRep, err := goldbergtarjan.CertifyGoldbergTarjan(gtSpec)
	if err != nil {
		return nil, err
	}
	bnRep, err := bannai.ScanBannai(bnSpec)
	if err != nil {
		return nil, err
	}
	aaaRep, err := aaa.SolveAAA(aaaSpec)
	if err != nil {
		return nil, err
	}
	return &Wave72AssuranceBundle{
		HighestOrdinal: aaa.PrimitiveOrdinal,
		ZhuTakaoka:     ztRep,
		GoldbergTarjan: gtRep,
		Bannai:         bnRep,
		AAA:            aaaRep,
		AllPassed:      ztRep.GateZhuTakaokaSafe && gtRep.GateGoldbergTarjanSafe && bnRep.GateBannaiSafe && aaaRep.GateAAASafe,
	}, nil
}

// Wave73AssuranceBundle composes all four Wave 73 standalone RawGo primitives (513..516)
// through their public APIs.
type Wave73AssuranceBundle struct {
	HighestOrdinal   int                                      `json:"highest_ordinal"`
	FJS              *fjs.FJSReport                           `json:"fjs"`
	NagamochiIbaraki *nagamochiibaraki.NagamochiIbarakiReport `json:"nagamochi_ibaraki"`
	Booth            *booth.BoothReport                       `json:"booth"`
	Thiele           *thiele.ThieleReport                     `json:"thiele"`
	AllPassed        bool                                     `json:"all_passed"`
}

// VerifyWave73Assurance executes all four Wave 73 mathematical certifiers in-process.
func VerifyWave73Assurance(
	fjsSpec fjs.FJSSpec,
	niSpec nagamochiibaraki.NagamochiIbarakiSpec,
	bthSpec booth.BoothSpec,
	thlSpec thiele.ThieleSpec,
) (*Wave73AssuranceBundle, error) {
	fjsRep, err := fjs.CertifyFJS(fjsSpec)
	if err != nil {
		return nil, err
	}
	niRep, err := nagamochiibaraki.CertifyNagamochiIbaraki(niSpec)
	if err != nil {
		return nil, err
	}
	bthRep, err := booth.ScanBooth(bthSpec)
	if err != nil {
		return nil, err
	}
	thlRep, err := thiele.SolveThiele(thlSpec)
	if err != nil {
		return nil, err
	}
	return &Wave73AssuranceBundle{
		HighestOrdinal:   thiele.PrimitiveOrdinal,
		FJS:              fjsRep,
		NagamochiIbaraki: niRep,
		Booth:            bthRep,
		Thiele:           thlRep,
		AllPassed:        fjsRep.GateFJSSafe && niRep.GateNagamochiIbarakiSafe && bthRep.GateBoothSafe && thlRep.GateThieleSafe,
	}, nil
}

// Wave74AssuranceBundle composes all four Wave 74 standalone RawGo primitives (517..520)
// through their public APIs.
type Wave74AssuranceBundle struct {
	HighestOrdinal  int                                    `json:"highest_ordinal"`
	ReverseColussi  *reversecolussi.ReverseColussiReport   `json:"reverse_colussi"`
	Matula          *matula.MatulaReport                   `json:"matula"`
	ShiloachVishkin *shiloachvishkin.ShiloachVishkinReport `json:"shiloach_vishkin"`
	BulirschStoer   *bulirschstoer.BulirschStoerReport     `json:"bulirsch_stoer"`
	AllPassed       bool                                   `json:"all_passed"`
}

// VerifyWave74Assurance executes all four Wave 74 mathematical certifiers in-process.
func VerifyWave74Assurance(
	rcSpec reversecolussi.ReverseColussiSpec,
	matSpec matula.MatulaSpec,
	svSpec shiloachvishkin.ShiloachVishkinSpec,
	bsSpec bulirschstoer.BulirschStoerSpec,
) (*Wave74AssuranceBundle, error) {
	rcRep, err := reversecolussi.CertifyReverseColussi(rcSpec)
	if err != nil {
		return nil, err
	}
	matRep, err := matula.CertifyMatula(matSpec)
	if err != nil {
		return nil, err
	}
	svRep, err := shiloachvishkin.ScanShiloachVishkin(svSpec)
	if err != nil {
		return nil, err
	}
	bsRep, err := bulirschstoer.SolveBulirschStoer(bsSpec)
	if err != nil {
		return nil, err
	}
	return &Wave74AssuranceBundle{
		HighestOrdinal:  bulirschstoer.PrimitiveOrdinal,
		ReverseColussi:  rcRep,
		Matula:          matRep,
		ShiloachVishkin: svRep,
		BulirschStoer:   bsRep,
		AllPassed:       rcRep.GateReverseColussiSafe && matRep.GateMatulaSafe && svRep.GateShiloachVishkinSafe && bsRep.GateBulirschStoerSafe,
	}, nil
}

// Wave75AssuranceBundle composes all four Wave 75 standalone RawGo primitives (521..524)
// through their public APIs.
type Wave75AssuranceBundle struct {
	HighestOrdinal int                            `json:"highest_ordinal"`
	TunedBM        *tunedbm.TunedBMReport         `json:"tuned_bm"`
	GabowMinCut    *gabowmincut.GabowMinCutReport `json:"gabow_min_cut"`
	Jeuring        *jeuring.JeuringReport         `json:"jeuring"`
	WynnEpsilon    *wynnepsilon.WynnEpsilonReport `json:"wynn_epsilon"`
	AllPassed      bool                           `json:"all_passed"`
}

// VerifyWave75Assurance executes all four Wave 75 mathematical certifiers in-process.
func VerifyWave75Assurance(
	tbmSpec tunedbm.TunedBMSpec,
	gbwSpec gabowmincut.GabowMinCutSpec,
	jrgSpec jeuring.JeuringSpec,
	wynSpec wynnepsilon.WynnEpsilonSpec,
) (*Wave75AssuranceBundle, error) {
	tbmRep, err := tunedbm.CertifyTunedBM(tbmSpec)
	if err != nil {
		return nil, err
	}
	gbwRep, err := gabowmincut.CertifyGabowMinCut(gbwSpec)
	if err != nil {
		return nil, err
	}
	jrgRep, err := jeuring.ScanJeuring(jrgSpec)
	if err != nil {
		return nil, err
	}
	wynRep, err := wynnepsilon.SolveWynnEpsilon(wynSpec)
	if err != nil {
		return nil, err
	}
	return &Wave75AssuranceBundle{
		HighestOrdinal: wynnepsilon.PrimitiveOrdinal,
		TunedBM:        tbmRep,
		GabowMinCut:    gbwRep,
		Jeuring:        jrgRep,
		WynnEpsilon:    wynRep,
		AllPassed:      tbmRep.GateTunedBMSafe && gbwRep.GateGabowMinCutSafe && jrgRep.GateJeuringSafe && wynRep.GateWynnEpsilonSafe,
	}, nil
}

// Wave76AssuranceBundle composes all four Wave 76 standalone RawGo primitives (525..528)
// through their public APIs.
type Wave76AssuranceBundle struct {
	HighestOrdinal      int                                            `json:"highest_ordinal"`
	ApostolicoGiancarlo *apostolicogiancarlo.ApostolicoGiancarloReport `json:"apostolico_giancarlo"`
	PadbergRao          *padbergrao.PadbergRaoReport                   `json:"padberg_rao"`
	KarpMillerRosenberg *karpmillerrosenberg.KarpMillerRosenbergReport `json:"karp_miller_rosenberg"`
	LevinU              *levinu.LevinUReport                           `json:"levin_u"`
	AllPassed           bool                                           `json:"all_passed"`
}

// VerifyWave76Assurance executes all four Wave 76 mathematical certifiers in-process.
func VerifyWave76Assurance(
	agSpec apostolicogiancarlo.ApostolicoGiancarloSpec,
	pbrSpec padbergrao.PadbergRaoSpec,
	kmrSpec karpmillerrosenberg.KarpMillerRosenbergSpec,
	lvuSpec levinu.LevinUSpec,
) (*Wave76AssuranceBundle, error) {
	agRep, err := apostolicogiancarlo.CertifyApostolicoGiancarlo(agSpec)
	if err != nil {
		return nil, err
	}
	pbrRep, err := padbergrao.CertifyPadbergRao(pbrSpec)
	if err != nil {
		return nil, err
	}
	kmrRep, err := karpmillerrosenberg.ScanKarpMillerRosenberg(kmrSpec)
	if err != nil {
		return nil, err
	}
	lvuRep, err := levinu.SolveLevinU(lvuSpec)
	if err != nil {
		return nil, err
	}
	return &Wave76AssuranceBundle{
		HighestOrdinal:      levinu.PrimitiveOrdinal,
		ApostolicoGiancarlo: agRep,
		PadbergRao:          pbrRep,
		KarpMillerRosenberg: kmrRep,
		LevinU:              lvuRep,
		AllPassed:           agRep.GateApostolicoGiancarloSafe && pbrRep.GatePadbergRaoSafe && kmrRep.GateKMRSafe && lvuRep.GateLevinUSafe,
	}, nil
}

// Wave77AssuranceBundle composes all four Wave 77 standalone RawGo primitives (529..532,
// crossing the 530-Primitive Milestone!) through their public APIs.
type Wave77AssuranceBundle struct {
	HighestOrdinal          int                                                    `json:"highest_ordinal"`
	BreslauerColussiMignosi *breslauercolussimignosi.BreslauerColussiMignosiReport `json:"breslauer_colussi_mignosi"`
	GoldbergRao             *goldbergrao.GoldbergRaoReport                         `json:"goldberg_rao"`
	GusfieldTandem          *gusfieldtandem.GusfieldTandemReport                   `json:"gusfield_tandem"`
	Weniger                 *weniger.WenigerReport                                 `json:"weniger"`
	AllPassed               bool                                                   `json:"all_passed"`
}

// VerifyWave77Assurance executes all four Wave 77 mathematical certifiers in-process.
func VerifyWave77Assurance(
	bcmSpec breslauercolussimignosi.BreslauerColussiMignosiSpec,
	gbrSpec goldbergrao.GoldbergRaoSpec,
	gtdSpec gusfieldtandem.GusfieldTandemSpec,
	wenSpec weniger.WenigerSpec,
) (*Wave77AssuranceBundle, error) {
	bcmRep, err := breslauercolussimignosi.CertifyBreslauerColussiMignosi(bcmSpec)
	if err != nil {
		return nil, err
	}
	gbrRep, err := goldbergrao.CertifyGoldbergRao(gbrSpec)
	if err != nil {
		return nil, err
	}
	gtdRep, err := gusfieldtandem.ScanGusfieldTandem(gtdSpec)
	if err != nil {
		return nil, err
	}
	wenRep, err := weniger.SolveWeniger(wenSpec)
	if err != nil {
		return nil, err
	}
	return &Wave77AssuranceBundle{
		HighestOrdinal:          weniger.PrimitiveOrdinal,
		BreslauerColussiMignosi: bcmRep,
		GoldbergRao:             gbrRep,
		GusfieldTandem:          gtdRep,
		Weniger:                 wenRep,
		AllPassed:               bcmRep.GateBreslauerColussiMignosiSafe && gbrRep.GateGoldbergRaoSafe && gtdRep.GateGusfieldTandemSafe && wenRep.GateWenigerSafe,
	}, nil
}

// Wave78AssuranceBundle composes all four Wave 78 standalone RawGo primitives (533..536)
// through their supported public APIs.
type Wave78AssuranceBundle struct {
	HighestOrdinal     int                                          `json:"highest_ordinal"`
	ColussiGalil       *colussigalil.ColussiGalilReport             `json:"colussi_galil"`
	CherkasskyGoldberg *cherkasskygoldberg.CherkasskyGoldbergReport `json:"cherkassky_goldberg"`
	SmythRun           *smythrun.SmythRunReport                     `json:"smyth_run"`
	Borwein            *borwein.BorweinReport                       `json:"borwein"`
	AllPassed          bool                                         `json:"all_passed"`
}

// VerifyWave78Assurance executes all four Wave 78 mathematical certifiers in-process.
func VerifyWave78Assurance(
	cglSpec colussigalil.ColussiGalilSpec,
	chgSpec cherkasskygoldberg.CherkasskyGoldbergSpec,
	smrSpec smythrun.SmythRunSpec,
	brwSpec borwein.BorweinSpec,
) (*Wave78AssuranceBundle, error) {
	cglRep, err := colussigalil.CertifyColussiGalil(cglSpec)
	if err != nil {
		return nil, err
	}
	chgRep, err := cherkasskygoldberg.CertifyCherkasskyGoldberg(chgSpec)
	if err != nil {
		return nil, err
	}
	smrRep, err := smythrun.ScanSmythRun(smrSpec)
	if err != nil {
		return nil, err
	}
	brwRep, err := borwein.SolveBorwein(brwSpec)
	if err != nil {
		return nil, err
	}
	return &Wave78AssuranceBundle{
		HighestOrdinal:     borwein.PrimitiveOrdinal,
		ColussiGalil:       cglRep,
		CherkasskyGoldberg: chgRep,
		SmythRun:           smrRep,
		Borwein:            brwRep,
		AllPassed:          cglRep.GateColussiGalilSafe && chgRep.GateCherkasskyGoldbergSafe && smrRep.GateSmythRunSafe && brwRep.GateBorweinSafe,
	}, nil
}

// Wave79AssuranceBundle composes all four Wave 79 standalone RawGo primitives (537..540,
// crossing the 540-Primitive Milestone!) through their supported public APIs.
type Wave79AssuranceBundle struct {
	HighestOrdinal    int                                        `json:"highest_ordinal"`
	CrochemoreRiposta *crochemoreriposta.CrochemoreRipostaReport `json:"crochemore_riposta"`
	OrlinMaxFlow      *orlinmaxflow.OrlinMaxFlowReport           `json:"orlin_max_flow"`
	FranekSmyth       *franeksmyth.FranekSmythReport             `json:"franek_smyth"`
	Homeier           *homeier.HomeierReport                     `json:"homeier"`
	AllPassed         bool                                       `json:"all_passed"`
}

// VerifyWave79Assurance executes all four Wave 79 mathematical certifiers in-process.
func VerifyWave79Assurance(
	crpSpec crochemoreriposta.CrochemoreRipostaSpec,
	orlSpec orlinmaxflow.OrlinMaxFlowSpec,
	fsmSpec franeksmyth.FranekSmythSpec,
	hmrSpec homeier.HomeierSpec,
) (*Wave79AssuranceBundle, error) {
	crpRep, err := crochemoreriposta.CertifyCrochemoreRiposta(crpSpec)
	if err != nil {
		return nil, err
	}
	orlRep, err := orlinmaxflow.CertifyOrlinMaxFlow(orlSpec)
	if err != nil {
		return nil, err
	}
	fsmRep, err := franeksmyth.ScanFranekSmyth(fsmSpec)
	if err != nil {
		return nil, err
	}
	hmrRep, err := homeier.SolveHomeier(hmrSpec)
	if err != nil {
		return nil, err
	}
	return &Wave79AssuranceBundle{
		HighestOrdinal:    homeier.PrimitiveOrdinal,
		CrochemoreRiposta: crpRep,
		OrlinMaxFlow:      orlRep,
		FranekSmyth:       fsmRep,
		Homeier:           hmrRep,
		AllPassed:         crpRep.GateCrochemoreRipostaSafe && orlRep.GateOrlinMaxFlowSafe && fsmRep.GateFranekSmythSafe && hmrRep.GateHomeierSafe,
	}, nil
}

// Wave80AssuranceBundle composes all four Wave 80 standalone RawGo primitives (541..544)
// through their supported public APIs.
type Wave80AssuranceBundle struct {
	HighestOrdinal int                                  `json:"highest_ordinal"`
	TwoAlphabet    *twoalphabet.TwoAlphabetReport       `json:"two_alphabet"`
	KingRao        *kingrao.KingRaoReport               `json:"king_rao"`
	DeolindaLyndon *deolindalyndon.DeolindaLyndonReport `json:"deolinda_lyndon"`
	SidiW          *sidiw.SidiWReport                   `json:"sidi_w"`
	AllPassed      bool                                 `json:"all_passed"`
}

// VerifyWave80Assurance executes all four Wave 80 mathematical certifiers in-process.
func VerifyWave80Assurance(
	twaSpec twoalphabet.TwoAlphabetSpec,
	krgSpec kingrao.KingRaoSpec,
	dlnSpec deolindalyndon.DeolindaLyndonSpec,
	sdwSpec sidiw.SidiWSpec,
) (*Wave80AssuranceBundle, error) {
	twaRep, err := twoalphabet.CertifyTwoAlphabet(twaSpec)
	if err != nil {
		return nil, err
	}
	krgRep, err := kingrao.CertifyKingRao(krgSpec)
	if err != nil {
		return nil, err
	}
	dlnRep, err := deolindalyndon.ScanDeolindaLyndon(dlnSpec)
	if err != nil {
		return nil, err
	}
	sdwRep, err := sidiw.SolveSidiW(sdwSpec)
	if err != nil {
		return nil, err
	}
	return &Wave80AssuranceBundle{
		HighestOrdinal: sidiw.PrimitiveOrdinal,
		TwoAlphabet:    twaRep,
		KingRao:        krgRep,
		DeolindaLyndon: dlnRep,
		SidiW:          sdwRep,
		AllPassed:      twaRep.GateTwoAlphabetSafe && krgRep.GateKingRaoSafe && dlnRep.GateDeolindaLyndonSafe && sdwRep.GateSidiWSafe,
	}, nil
}

// Wave81AssuranceBundle composes all four Wave 81 standalone RawGo primitives (545..548)
// through their supported public APIs.
type Wave81AssuranceBundle struct {
	HighestOrdinal   int                                      `json:"highest_ordinal"`
	CrochemoreRytter *crochemorerytter.CrochemoreRytterReport `json:"crochemore_rytter"`
	PreflowPush      *preflowpush.PreflowPushReport           `json:"preflow_push"`
	BannaiStirling   *bannaistirling.BannaiStirlingReport     `json:"bannai_stirling"`
	LevinUTransform  *levinutransform.LevinUTransformReport   `json:"levin_u_transform"`
	AllPassed        bool                                     `json:"all_passed"`
}

// VerifyWave81Assurance executes all four Wave 81 mathematical certifiers in-process.
func VerifyWave81Assurance(
	crySpec crochemorerytter.CrochemoreRytterSpec,
	pfpSpec preflowpush.PreflowPushSpec,
	bstSpec bannaistirling.BannaiStirlingSpec,
	lvuSpec levinutransform.LevinUTransformSpec,
) (*Wave81AssuranceBundle, error) {
	cryRep, err := crochemorerytter.CertifyCrochemoreRytter(crySpec)
	if err != nil {
		return nil, err
	}
	pfpRep, err := preflowpush.CertifyPreflowPush(pfpSpec)
	if err != nil {
		return nil, err
	}
	bstRep, err := bannaistirling.ScanBannaiStirling(bstSpec)
	if err != nil {
		return nil, err
	}
	lvuRep, err := levinutransform.SolveLevinUTransform(lvuSpec)
	if err != nil {
		return nil, err
	}
	return &Wave81AssuranceBundle{
		HighestOrdinal:   levinutransform.PrimitiveOrdinal,
		CrochemoreRytter: cryRep,
		PreflowPush:      pfpRep,
		BannaiStirling:   bstRep,
		LevinUTransform:  lvuRep,
		AllPassed:        cryRep.GateCrochemoreRytterSafe && pfpRep.GatePreflowPushSafe && bstRep.GateBannaiStirlingSafe && lvuRep.GateLevinUTransformSafe,
	}, nil
}

// Wave82AssuranceBundle composes all four Wave 82 standalone RawGo primitives (549..552,
// crossing the 550-Primitive Milestone with mkmflow!) through their supported public APIs.
type Wave82AssuranceBundle struct {
	HighestOrdinal       int                              `json:"highest_ordinal"`
	Includes550Milestone bool                             `json:"includes_550_milestone"`
	GalilAmir            *galilamir.GalilAmirReport       `json:"galil_amir"`
	MKMFlow              *mkmflow.MKMFlowReport           `json:"mkm_flow"`
	KolpakovRuns         *kolpakovruns.KolpakovRunsReport `json:"kolpakov_runs"`
	BrezinShanks         *brezinshanks.BrezinShanksReport `json:"brezin_shanks"`
	AllPassed            bool                             `json:"all_passed"`
}

// VerifyWave82Assurance executes all four Wave 82 mathematical certifiers in-process.
func VerifyWave82Assurance(
	gamSpec galilamir.GalilAmirSpec,
	mkmSpec mkmflow.MKMFlowSpec,
	klrSpec kolpakovruns.KolpakovRunsSpec,
	bzsSpec brezinshanks.BrezinShanksSpec,
) (*Wave82AssuranceBundle, error) {
	gamRep, err := galilamir.CertifyGalilAmir(gamSpec)
	if err != nil {
		return nil, err
	}
	mkmRep, err := mkmflow.CertifyMKMFlow(mkmSpec)
	if err != nil {
		return nil, err
	}
	klrRep, err := kolpakovruns.ScanKolpakovRuns(klrSpec)
	if err != nil {
		return nil, err
	}
	bzsRep, err := brezinshanks.SolveBrezinShanks(bzsSpec)
	if err != nil {
		return nil, err
	}
	return &Wave82AssuranceBundle{
		HighestOrdinal:       brezinshanks.PrimitiveOrdinal,
		Includes550Milestone: mkmRep.IsMilestone550 && mkmRep.PrimitiveOrdinal == 550,
		GalilAmir:            gamRep,
		MKMFlow:              mkmRep,
		KolpakovRuns:         klrRep,
		BrezinShanks:         bzsRep,
		AllPassed:            gamRep.GateGalilAmirSafe && mkmRep.GateMKMFlowSafe && klrRep.GateKolpakovRunsSafe && bzsRep.GateBrezinShanksSafe,
	}, nil
}

// Wave83AssuranceBundle composes all four Wave 83 standalone RawGo primitives (553..556)
// through their supported public APIs.
type Wave83AssuranceBundle struct {
	HighestOrdinal  int                                    `json:"highest_ordinal"`
	VishkinWitness  *vishkinwitness.VishkinWitnessReport   `json:"vishkin_witness"`
	KarzanovFlow    *karzanovflow.KarzanovFlowReport       `json:"karzanov_flow"`
	MainLorentzRuns *mainlorentzruns.MainLorentzRunsReport `json:"main_lorentz_runs"`
	LubkinW         *lubkinw.LubkinWReport                 `json:"lubkin_w"`
	AllPassed       bool                                   `json:"all_passed"`
}

// VerifyWave83Assurance executes all four Wave 83 mathematical certifiers in-process.
func VerifyWave83Assurance(
	vkwSpec vishkinwitness.VishkinWitnessSpec,
	krzSpec karzanovflow.KarzanovFlowSpec,
	mlrSpec mainlorentzruns.MainLorentzRunsSpec,
	lbwSpec lubkinw.LubkinWSpec,
) (*Wave83AssuranceBundle, error) {
	vkwRep, err := vishkinwitness.CertifyVishkinWitness(vkwSpec)
	if err != nil {
		return nil, err
	}
	krzRep, err := karzanovflow.CertifyKarzanovFlow(krzSpec)
	if err != nil {
		return nil, err
	}
	mlrRep, err := mainlorentzruns.ScanMainLorentzRuns(mlrSpec)
	if err != nil {
		return nil, err
	}
	lbwRep, err := lubkinw.SolveLubkinW(lbwSpec)
	if err != nil {
		return nil, err
	}
	return &Wave83AssuranceBundle{
		HighestOrdinal:  lubkinw.PrimitiveOrdinal,
		VishkinWitness:  vkwRep,
		KarzanovFlow:    krzRep,
		MainLorentzRuns: mlrRep,
		LubkinW:         lbwRep,
		AllPassed:       vkwRep.GateVishkinWitnessSafe && krzRep.GateKarzanovFlowSafe && mlrRep.GateMainLorentzRunsSafe && lbwRep.GateLubkinWSafe,
	}, nil
}

// Wave84AssuranceConfig configures in-process MVC verification across Wave 84 (557..560 — 560th Milestone!).
type Wave84AssuranceConfig struct {
	ColeDuel             coleduel.ColeDuelSpec
	CheriyanFlow         cheriyanflow.CheriyanFlowSpec
	CrochemoreIliopoulos crochemoreiliopoulos.CrochemoreIliopoulosSpec
	WynnRho              wynnrho.WynnRhoSpec
}

// DefaultWave84AssuranceConfig returns canonical equilibrium presets for Wave 84 (557..560).
func DefaultWave84AssuranceConfig() Wave84AssuranceConfig {
	return Wave84AssuranceConfig{
		ColeDuel:             coleduel.PresetColeDuelSpec("clean_cole_harmonic_lsm", "mvc-coleduel-557"),
		CheriyanFlow:         cheriyanflow.PresetCheriyanFlowSpec("cheriyan_highest_label_optimal", "mvc-cheriyanflow-558"),
		CrochemoreIliopoulos: crochemoreiliopoulos.PresetCrochemoreIliopoulosSpec("clean_lyndon_cubic_free_traces", "mvc-crochemoreiliopoulos-559"),
		WynnRho:              wynnrho.PresetWynnRhoSpec("wynn_rho_milestone_560_equilibrium", "mvc-wynnrho-560th-milestone"),
	}
}

// Wave84AssuranceBundle composes all four Wave 84 standalone RawGo primitives (557..560,
// crossing the 560-Primitive Milestone with wynnrho!) through their supported public APIs.
type Wave84AssuranceBundle struct {
	HighestOrdinal       int                                              `json:"highest_ordinal"`
	Includes560Milestone bool                                             `json:"includes_560_milestone"`
	ColeDuel             *coleduel.ColeDuelReport                         `json:"cole_duel"`
	CheriyanFlow         *cheriyanflow.CheriyanFlowReport                 `json:"cheriyan_flow"`
	CrochemoreIliopoulos *crochemoreiliopoulos.CrochemoreIliopoulosReport `json:"crochemore_iliopoulos"`
	WynnRho              *wynnrho.WynnRhoReport                           `json:"wynn_rho"`
	AllPassed            bool                                             `json:"all_passed"`
}

// VerifyWave84Assurance executes all four Wave 84 mathematical certifiers in-process.
func VerifyWave84Assurance(cfg Wave84AssuranceConfig) (*Wave84AssuranceBundle, error) {
	cldRep, err := coleduel.CertifyColeDuel(cfg.ColeDuel)
	if err != nil {
		return nil, err
	}
	chfRep, err := cheriyanflow.CertifyCheriyanFlow(cfg.CheriyanFlow)
	if err != nil {
		return nil, err
	}
	cilRep, err := crochemoreiliopoulos.ScanCrochemoreIliopoulos(cfg.CrochemoreIliopoulos)
	if err != nil {
		return nil, err
	}
	wrhRep, err := wynnrho.SolveWynnRho(cfg.WynnRho)
	if err != nil {
		return nil, err
	}
	return &Wave84AssuranceBundle{
		HighestOrdinal:       wynnrho.PrimitiveOrdinal,
		Includes560Milestone: wrhRep.IsMilestone560 && wrhRep.PrimitiveOrdinal == 560,
		ColeDuel:             cldRep,
		CheriyanFlow:         chfRep,
		CrochemoreIliopoulos: cilRep,
		WynnRho:              wrhRep,
		AllPassed:            cldRep.GateColeDuelSafe && chfRep.GateCheriyanFlowSafe && cilRep.GateCrochemoreIliopoulosSafe && wrhRep.GateWynnRhoSafe,
	}, nil
}
