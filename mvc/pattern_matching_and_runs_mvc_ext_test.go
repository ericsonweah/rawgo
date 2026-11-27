// Domain MVC Verification Suite: Exact/Approximate Stringology, Periodic Runs Combinatorics & Network Flow Assurance (Part I).
package mvc_test

import (
	"testing"

	"github.com/ericsonweah/rawgo/mvc"
	"github.com/ericsonweah/rawgo/primitives/aaa"
	"github.com/ericsonweah/rawgo/primitives/bannai"
	"github.com/ericsonweah/rawgo/primitives/bannaistirling"
	"github.com/ericsonweah/rawgo/primitives/booth"
	"github.com/ericsonweah/rawgo/primitives/borwein"
	"github.com/ericsonweah/rawgo/primitives/brezinshanks"
	"github.com/ericsonweah/rawgo/primitives/bulirschstoer"
	"github.com/ericsonweah/rawgo/primitives/cherkasskygoldberg"
	"github.com/ericsonweah/rawgo/primitives/colussigalil"
	"github.com/ericsonweah/rawgo/primitives/crochemoreriposta"
	"github.com/ericsonweah/rawgo/primitives/crochemorerytter"
	"github.com/ericsonweah/rawgo/primitives/deolindalyndon"
	"github.com/ericsonweah/rawgo/primitives/fjs"
	"github.com/ericsonweah/rawgo/primitives/franeksmyth"
	"github.com/ericsonweah/rawgo/primitives/galilamir"
	"github.com/ericsonweah/rawgo/primitives/goldbergtarjan"
	"github.com/ericsonweah/rawgo/primitives/homeier"
	"github.com/ericsonweah/rawgo/primitives/karzanovflow"
	"github.com/ericsonweah/rawgo/primitives/kingrao"
	"github.com/ericsonweah/rawgo/primitives/kolpakovruns"
	"github.com/ericsonweah/rawgo/primitives/levinutransform"
	"github.com/ericsonweah/rawgo/primitives/lubkinw"
	"github.com/ericsonweah/rawgo/primitives/mainlorentzruns"
	"github.com/ericsonweah/rawgo/primitives/matula"
	"github.com/ericsonweah/rawgo/primitives/mkmflow"
	"github.com/ericsonweah/rawgo/primitives/nagamochiibaraki"
	"github.com/ericsonweah/rawgo/primitives/orlinmaxflow"
	"github.com/ericsonweah/rawgo/primitives/preflowpush"
	"github.com/ericsonweah/rawgo/primitives/reversecolussi"
	"github.com/ericsonweah/rawgo/primitives/shiloachvishkin"
	"github.com/ericsonweah/rawgo/primitives/sidiw"
	"github.com/ericsonweah/rawgo/primitives/smythrun"
	"github.com/ericsonweah/rawgo/primitives/thiele"
	"github.com/ericsonweah/rawgo/primitives/twoalphabet"
	"github.com/ericsonweah/rawgo/primitives/vishkinwitness"
	"github.com/ericsonweah/rawgo/primitives/zhutakaoka"
)

func TestWave72MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave72Assurance(
		zhutakaoka.PresetZhuTakaokaSpec("certified_zhutakaoka_clean", "mvc-zt"),
		goldbergtarjan.PresetGoldbergTarjanSpec("certified_goldbergtarjan_hlpp_resilient", "mvc-gt"),
		bannai.PresetBannaiSpec("certified_bannai_lyndon_clean", "mvc-bn"),
		aaa.PresetAAASpec("certified_aaa_rational_optimal", "mvc-aaa"),
	)
	if err != nil {
		t.Fatalf("VerifyWave72Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 512 {
		t.Fatalf("unexpected Wave 72 bundle: %+v", bundle)
	}
}

func TestWave73MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave73Assurance(
		fjs.PresetFJSSpec("certified_fjs_clean", "mvc-fjs"),
		nagamochiibaraki.PresetNagamochiIbarakiSpec("certified_nagamochi_resilient", "mvc-ni"),
		booth.PresetBoothSpec("certified_booth_clean", "mvc-booth"),
		thiele.PresetThieleSpec("certified_thiele_optimal", "mvc-thiele"),
	)
	if err != nil {
		t.Fatalf("VerifyWave73Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 516 {
		t.Fatalf("unexpected Wave 73 bundle: %+v", bundle)
	}
}

func TestWave74MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave74Assurance(
		reversecolussi.PresetReverseColussiSpec("certified_reversecolussi_clean", "mvc-517"),
		matula.PresetMatulaSpec("certified_matula_resilient", "mvc-518"),
		shiloachvishkin.PresetShiloachVishkinSpec("certified_shiloach_clean", "mvc-519"),
		bulirschstoer.PresetBulirschStoerSpec("certified_bulirsch_optimal", "mvc-520"),
	)
	if err != nil {
		t.Fatalf("VerifyWave74Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 520 {
		t.Fatalf("unexpected Wave 74 MVC bundle: %+v", bundle)
	}
}

func TestWave78MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave78Assurance(
		colussigalil.PresetColussiGalilSpec("clean_seccomp_bpf_audit", "mvc-cgl-533"),
		cherkasskygoldberg.PresetCherkasskyGoldbergSpec("resilient_anycast_mesh", "mvc-chg-534"),
		smythrun.PresetSmythRunSpec("clean_aperiodic_span_trace", "mvc-smr-535"),
		borwein.PresetBorweinSpec("chebyshev_rebate_equilibrium", "mvc-brw-536"),
	)
	if err != nil {
		t.Fatalf("VerifyWave78Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 536 {
		t.Fatalf("unexpected Wave 78 bundle: %+v", bundle)
	}
}

func TestWave79MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave79Assurance(
		crochemoreriposta.PresetCrochemoreRipostaSpec("clean_apparmor_lsm_stream", "mvc-crp-537"),
		orlinmaxflow.PresetOrlinMaxFlowSpec("compact_abundant_fabric", "mvc-orl-538"),
		franeksmyth.PresetFranekSmythSpec("clean_subcubic_spans", "mvc-fsm-539"),
		homeier.PresetHomeierSpec("homeier_j_horizon_equilibrium", "mvc-hmr-540"),
	)
	if err != nil {
		t.Fatalf("VerifyWave79Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 540 {
		t.Fatalf("unexpected Wave 79 540th-milestone bundle: %+v", bundle)
	}
}

func TestWave80MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave80Assurance(
		twoalphabet.PresetTwoAlphabetSpec("clean_ordered_seccomp_stream", "mvc-twa-541"),
		kingrao.PresetKingRaoSpec("designated_game_fabric_optimal", "mvc-krg-542"),
		deolindalyndon.PresetDeolindaLyndonSpec("clean_lyndon_tree_traces", "mvc-dln-543"),
		sidiw.PresetSidiWSpec("sidi_w_asymptotic_equilibrium", "mvc-sdw-544"),
	)
	if err != nil {
		t.Fatalf("VerifyWave80Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 544 {
		t.Fatalf("unexpected Wave 80 bundle: %+v", bundle)
	}
}

func TestWave81MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave81Assurance(
		crochemorerytter.PresetCrochemoreRytterSpec("clean_prefix_cube_lsm", "mvc-cry-545"),
		preflowpush.PresetPreflowPushSpec("excess_scaling_fabric_optimal", "mvc-pfp-546"),
		bannaistirling.PresetBannaiStirlingSpec("clean_high_entropy_attractor", "mvc-bst-547"),
		levinutransform.PresetLevinUTransformSpec("levin_dm_horizon_equilibrium", "mvc-lvu-548"),
	)
	if err != nil {
		t.Fatalf("VerifyWave81Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 548 {
		t.Fatalf("unexpected Wave 81 bundle: %+v", bundle)
	}
}

func TestWave82MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave82Assurance(
		galilamir.PresetGalilAmirSpec("clean_witness_duel_lsm", "mvc-gam-549"),
		mkmflow.PresetMKMFlowSpec("mkm_potential_fabric_optimal", "mvc-mkm-550"),
		kolpakovruns.PresetKolpakovRunsSpec("clean_aperiodic_gapped_traces", "mvc-klr-551"),
		brezinshanks.PresetBrezinShanksSpec("theta_lozenge_equilibrium", "mvc-bzs-552"),
	)
	if err != nil {
		t.Fatalf("VerifyWave82Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.Includes550Milestone || bundle.HighestOrdinal != 552 {
		t.Fatalf("unexpected Wave 82 bundle: %+v", bundle)
	}
}

func TestWave83MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave83Assurance(
		vishkinwitness.PresetVishkinWitnessSpec("clean_deterministic_sample_lsm", "mvc-vkw-553"),
		karzanovflow.PresetKarzanovFlowSpec("karzanov_wave_fabric_optimal", "mvc-krz-554"),
		mainlorentzruns.PresetMainLorentzRunsSpec("clean_squarefree_thuemorse", "mvc-mlr-555"),
		lubkinw.PresetLubkinWSpec("lubkin_w_horizon_equilibrium", "mvc-lbw-556"),
	)
	if err != nil {
		t.Fatalf("VerifyWave83Assurance: %v", err)
	}
	if !bundle.AllPassed || bundle.HighestOrdinal != 556 {
		t.Fatalf("unexpected Wave 83 bundle: %+v", bundle)
	}
}

func TestWave84MVCComposition(t *testing.T) {
	bundle, err := mvc.VerifyWave84Assurance(mvc.DefaultWave84AssuranceConfig())
	if err != nil {
		t.Fatalf("VerifyWave84Assurance: %v", err)
	}
	if !bundle.AllPassed || !bundle.Includes560Milestone || bundle.HighestOrdinal != 560 {
		t.Fatalf("expected 560th Milestone Wave 84 bundle to pass, got %+v", bundle)
	}
}
