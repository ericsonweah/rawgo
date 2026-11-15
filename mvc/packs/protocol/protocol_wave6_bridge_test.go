package protocol_test

import (
	"testing"

	protocolpack "github.com/ericsonweah/rawgo/mvc/packs/protocol"
)

func TestProbeQUICV030MigrationZeroRTTAndDatagram(t *testing.T) {
	rep, err := protocolpack.ProbeQUICV030MigrationZeroRTTAndDatagram()
	if err != nil {
		t.Fatalf("ProbeQUICV030MigrationZeroRTTAndDatagram: %v", err)
	}
	if rep.Version != "v0.3.0" || !rep.AllVerified ||
		rep.MigrationCount != 1 || !rep.AntiAmplificationEnforced || !rep.PathChallengeResponseVerified ||
		!rep.ZeroRTTFirstAccepted || !rep.ZeroRTTReplayRejected || !rep.ZeroRTTUnsafeMethodRejected ||
		rep.NegotiatedMaxDatagramSize != 1200 || !rep.DatagramRoundTripVerified {
		t.Fatalf("unexpected QUIC v0.3.0 probe report: %+v", rep)
	}
}
